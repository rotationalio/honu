package server

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/ulid"
)

// Index queries stream the matching objects in index order in both stream formats, by
// index name or ID, with or without their documents, and never stream deleted objects.
func TestQueryIndex(t *testing.T) {
	srv, _ := newServer(t)
	serve(t, srv)

	turtles := &metadata.Collection{Name: "turtles", Indexes: []*metadata.Index{
		{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}},
		{Name: "country", Type: metadata.INDEX, Field: &metadata.Field{Name: "sightings.country", Type: metadata.StringField}},
		{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}},
		{Name: "seen", Type: metadata.INDEX, Field: &metadata.Field{Name: "seen", Type: metadata.TimeField}},
	}}
	require.NoError(t, srv.db.New(turtles), "could not create the turtles collection")

	// Five objects in ID order, created with values out of ID order; e is deleted.
	ids := make([]ulid.ULID, 5)
	for i := range ids {
		ids[i] = ulid.MakeSecure()
	}
	slices.SortFunc(ids, func(a, b ulid.ULID) int { return a.Compare(b) })
	a, b, c, d, e := ids[0], ids[1], ids[2], ids[3], ids[4]

	docs := map[ulid.ULID]string{
		a: `{"tag": "leatherback", "sightings": [{"country": "US"}, {"country": "MX"}], "length": 180, "seen": "2026-12-16T00:00:00Z"}`,
		b: `{"tag": "loggerhead", "sightings": [{"country": "US"}], "length": 95, "seen": "2026-12-14T00:00:00Z"}`,
		c: `{"tag": "green", "sightings": [{"country": "CR"}], "length": -1, "seen": "2026-12-15T00:00:00Z"}`,
		d: `{"tag": "hatchling", "length": 90}`,
		e: `{"tag": "olive", "sightings": [{"country": "US"}], "length": 70}`,
	}

	objects := "/v1/collections/turtles/objects"
	for _, id := range ids {
		header := http.Header{"Content-Type": {"application/json"}, api.HeaderObjectID: {id.String()}}
		requireStatus(t, doRequest(t, srv, http.MethodPost, objects, []byte(docs[id]), header), http.StatusCreated)
	}
	requireStatus(t, doRequest(t, srv, http.MethodDelete, objects+"/"+e.String(), nil, nil), http.StatusNoContent)

	formats := []struct {
		name   string
		accept []string
	}{
		{name: "Lani", accept: []string{"application/honu+lani"}},
		{name: "JSON", accept: []string{"application/json"}},
	}

	countryID := store.IndexID(turtles.ID, "country").String()
	tests := []struct {
		name     string
		path     string
		query    url.Values
		expected []ulid.ULID
	}{
		{"Exact", "country", url.Values{"value": {"US"}}, []ulid.ULID{a, b}},
		{"ExactByID", countryID, url.Values{"value": {"MX"}}, []ulid.ULID{a}},
		{"ExactNone", "country", url.Values{"value": {"CA"}}, nil},
		{"ExactInt", "length", url.Values{"value": {"90"}}, []ulid.ULID{d}},
		{"Unique", "tag", url.Values{"value": {"green"}}, []ulid.ULID{c}},
		{"UniqueNone", "tag", url.Values{"value": {"olive"}}, nil},
		{"Prefix", "tag", url.Values{"prefix": {"l"}}, []ulid.ULID{a, b}},
		{"WholeIndex", "length", nil, []ulid.ULID{c, d, b, a}},
		{"IntRange", "length", url.Values{"start": {"0"}, "end": {"180"}}, []ulid.ULID{d, b}},
		{"IntRangeOpenStart", "length", url.Values{"end": {"90"}}, []ulid.ULID{c}},
		{"IntRangeOpenEnd", "length", url.Values{"start": {"95"}}, []ulid.ULID{b, a}},
		{"TimeRange", "seen", url.Values{"start": {"2026-12-14T00:00:00Z"}, "end": {"2026-12-16T00:00:00Z"}}, []ulid.ULID{b, c}},
		{"TimeOrder", "seen", nil, []ulid.ULID{b, c, a}},
	}

	for _, tc := range tests {
		for _, format := range formats {
			t.Run(tc.name+"/"+format.name, func(t *testing.T) {
				rep := doRequest(t, srv, http.MethodGet, queryPath(tc.path, tc.query), nil, http.Header{"Accept": format.accept})
				requireStatus(t, rep, http.StatusOK)

				out := readStream(t, rep)
				require.Equal(t, tc.expected, out.ids(), "expected the matching objects in index order")
				require.Equal(t, http.StatusOK, out.status.Code, "expected the stream to complete")
				require.Equal(t, uint64(len(tc.expected)), out.status.Count, "expected the status to count the objects")

				for i, id := range out.ids() {
					require.JSONEq(t, docs[id], string(out.data[i]), "expected the document of each object")
				}
			})
		}
	}

	t.Run("NoData", func(t *testing.T) {
		for _, format := range formats {
			t.Run(format.name, func(t *testing.T) {
				query := url.Values{"value": {"US"}, "data": {"false"}}
				rep := doRequest(t, srv, http.MethodGet, queryPath("country", query), nil, http.Header{"Accept": format.accept})
				requireStatus(t, rep, http.StatusOK)

				out := readStream(t, rep)
				require.Equal(t, []ulid.ULID{a, b}, out.ids(), "expected the metadata of the matching objects")
				for i, data := range out.data {
					require.Empty(t, data, "expected no document bytes")
					require.Equal(t, "application/json", out.objects[i].MIME, "expected the metadata to be kept")
				}
			})
		}

		rep := doRequest(t, srv, http.MethodGet, queryPath("country", url.Values{"value": {"US"}, "data": {"true"}}), nil, nil)
		requireStatus(t, rep, http.StatusOK)
		out := readStream(t, rep)
		require.JSONEq(t, docs[a], string(out.data[0]), "data=true streams the documents")
	})

	t.Run("NoDataJSONNull", func(t *testing.T) {
		rep := doRequest(t, srv, http.MethodGet, queryPath("tag", url.Values{"value": {"green"}, "data": {"false"}}), nil, nil)
		requireStatus(t, rep, http.StatusOK)

		var line struct {
			Object map[string]json.RawMessage `json:"object"`
		}
		require.NoError(t, json.NewDecoder(rep.Body).Decode(&line), "could not decode the first line of the stream")
		require.Equal(t, "null", string(line.Object["data"]), "expected the data of a JSON object frame to be null")
	})

	t.Run("Errors", func(t *testing.T) {
		tests := []struct {
			name   string
			path   string
			query  url.Values
			code   int
			reply  string
			detail api.ErrorDetail
		}{
			{"UnknownIndex", "species", nil, http.StatusNotFound, errors.ErrNoIndex.Message, nil},
			{"UnknownIndexID", ulid.MakeSecure().String(), nil, http.StatusNotFound, errors.ErrNoIndex.Message, nil},
			{"MalformedInt", "length", url.Values{"value": {"long"}}, http.StatusBadRequest, `index "length": value does not match the type of the indexed field: string is not a INT value`, nil},
			{"MalformedTime", "seen", url.Values{"start": {"yesterday"}}, http.StatusBadRequest, `index "seen": value does not match the type of the indexed field: string is not a TIME value`, nil},
			{"ValueAndPrefix", "tag", url.Values{"value": {"a"}, "prefix": {"a"}}, http.StatusBadRequest, "specify only one of value or prefix: at most one of these fields may be specified", api.ErrorDetail{{Field: "value or prefix", Error: "at most one of these fields may be specified"}}},
			{"PrefixAndRange", "tag", url.Values{"prefix": {"a"}, "end": {"b"}}, http.StatusBadRequest, "specify only one of prefix or end: at most one of these fields may be specified", api.ErrorDetail{{Field: "prefix or end", Error: "at most one of these fields may be specified"}}},
			{"PrefixOnInt", "length", url.Values{"prefix": {"1"}}, http.StatusBadRequest, `index "length": prefix lookups are only supported on string and blob fields`, nil},
			{"DataFlag", "tag", url.Values{"data": {"maybe"}}, http.StatusBadRequest, "invalid field data: data must be true or false", api.ErrorDetail{{Field: "data", Error: errors.ErrInvalidDataFlag.Message}}},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				rep := doRequest(t, srv, http.MethodGet, queryPath(tc.path, tc.query), nil, http.Header{"Accept": {"application/json"}})
				require.Equal(t, tc.code, rep.StatusCode, "expected the error before the stream starts")

				reply := &api.Reply{}
				require.NoError(t, json.Unmarshal(readBody(t, rep), reply), "could not decode the error reply")
				require.Equal(t, tc.reply, reply.Error, "expected the reply to explain the error")
				require.Equal(t, tc.detail, reply.ErrorDetail, "expected the invalid fields of the query in the error details")
			})
		}

		rep := doRequest(t, srv, http.MethodGet, "/v1/collections/tortoises/indexes/tag/objects", nil, nil)
		requireError(t, rep, errors.ErrNoCollection)

		rep = doRequest(t, srv, http.MethodGet, queryPath("tag", nil), nil, http.Header{"Accept": {"application/msgpack"}})
		require.Equal(t, http.StatusNotAcceptable, rep.StatusCode, "expected a stream that cannot be negotiated to be rejected")
	})
}

// Returns the path of a query of the index of the turtles collection.
func queryPath(index string, query url.Values) string {
	path := "/v1/collections/turtles/indexes/" + index + "/objects"
	if len(query) > 0 {
		path += "?" + query.Encode()
	}
	return path
}

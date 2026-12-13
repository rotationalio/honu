package options_test

import (
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/index"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

// Checks that the options of an object list are parsed from the query of a request, and
// that invalid object IDs and flags are rejected.
func TestParseListOptions(t *testing.T) {
	start := ulid.MakeSecure()

	tests := []struct {
		name       string
		query      string
		start      ulid.ULID
		tombstones bool
		destroyed  bool
		err        error
		fields     []string
	}{
		{name: "Default", query: ""},
		{name: "Start", query: "start=" + start.String(), start: start},
		{name: "Tombstones", query: "tombstones=true", tombstones: true},
		{name: "Destroyed", query: "destroyed=1", destroyed: true},
		{name: "Both", query: "tombstones=true&destroyed=TRUE", tombstones: true, destroyed: true},
		{name: "False", query: "tombstones=false&destroyed=0"},
		{name: "InvalidStart", query: "start=duck", err: errors.ErrInvalidObjectID, fields: []string{"start"}},
		{name: "ZeroStart", query: "start=" + ulid.Zero.String(), err: errors.ErrInvalidObjectID, fields: []string{"start"}},
		{name: "InvalidTombstones", query: "tombstones=yes", err: errors.ErrInvalidListFlag, fields: []string{"tombstones"}},
		{name: "InvalidDestroyed", query: "destroyed=maybe", err: errors.ErrInvalidListFlag, fields: []string{"destroyed"}},
		{name: "AllInvalid", query: "start=duck&tombstones=yes&destroyed=maybe", err: errors.ErrInvalidObjectID, fields: []string{"start", "tombstones", "destroyed"}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			require.NoError(t, err, "could not parse the query")

			opts, err := options.ParseListOptions(query)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the query to be rejected")
				require.Nil(t, opts, "expected no options with an error")

				var verrs errors.ValidationErrors
				require.True(t, errors.As(err, &verrs), "invalid parameters must be reported as validation errors")
				fields := make([]string, 0, len(verrs))
				for _, verr := range verrs {
					fields = append(fields, verr.Field)
				}
				require.Equal(t, tc.fields, fields, "every invalid parameter must be reported by its name")
				return
			}

			require.NoError(t, err, "expected the query to be parsed")
			require.Equal(t, tc.start, opts.Start, "expected the start of the list")
			require.Equal(t, tc.tombstones, opts.IncludeTombstones, "expected the tombstones flag")
			require.Equal(t, tc.destroyed, opts.IncludeDestroyed, "expected the destroyed flag")
		})
	}
}

// Checks that the match of an index query is parsed from the query of a request in
// the text form of the index's field type, and that malformed queries are rejected.
func TestParseMatch(t *testing.T) {
	length := &metadata.Index{Name: "length", Type: metadata.INDEX, Field: &metadata.Field{Name: "length", Type: metadata.IntField}}
	tag := &metadata.Index{Name: "tag", Type: metadata.UNIQUE, Field: &metadata.Field{Name: "tag", Type: metadata.StringField}}
	seen := &metadata.Index{Name: "seen", Type: metadata.INDEX, Field: &metadata.Field{Name: "seen", Type: metadata.TimeField}}
	start := time.Date(2026, time.December, 14, 0, 0, 0, 0, time.UTC)

	tests := []struct {
		name     string
		query    string
		idx      *metadata.Index
		expected *options.Match
	}{
		{"none", "", length, &options.Match{}},
		{"other parameters", "data=false&tombstones=true", length, &options.Match{}},
		{"value", "value=90", length, &options.Match{Value: int64(90)}},
		{"empty string value", "value=", tag, &options.Match{Value: ""}},
		{"prefix", "prefix=log", tag, &options.Match{Prefix: "log"}},
		{"range", "start=-5&end=100", length, &options.Match{Start: int64(-5), End: int64(100)}},
		{"open start", "end=100", length, &options.Match{End: int64(100)}},
		{"time", "start=2026-12-14T00:00:00Z", seen, &options.Match{Start: start}},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			require.NoError(t, err, "could not parse the query")

			match, err := options.ParseMatch(query, tc.idx)
			require.NoError(t, err, "expected the query to be parsed")
			require.Equal(t, tc.expected, match, "expected the values in the Go type of the field")
		})
	}

	errs := []struct {
		name  string
		query string
		idx   *metadata.Index
		err   error
		reply string
	}{
		{"malformed value", "value=long", length, errors.ErrIndexLookup, `index "length": value does not match the type of the indexed field: string is not a INT value`},
		{"malformed end", "start=1&end=x", length, errors.ErrIndexLookup, `index "length": value does not match the type of the indexed field: string is not a INT value`},
		{"value and prefix", "value=a&prefix=a", tag, nil, "specify only one of value or prefix: at most one of these fields may be specified"},
		{"prefix and range", "prefix=a&end=b", tag, nil, "specify only one of prefix or end: at most one of these fields may be specified"},
		{"prefix on int", "prefix=1", length, index.ErrNoPrefix, `index "length": prefix lookups are only supported on string and blob fields`},
	}

	for _, tc := range errs {
		t.Run(tc.name, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			require.NoError(t, err, "could not parse the query")

			match, err := options.ParseMatch(query, tc.idx)
			require.Error(t, err, "expected the query to be rejected")
			require.Nil(t, match, "expected no match with an error")

			// A nil err is a match that sets more than one kind, which is reported as
			// validation errors rather than an index error.
			if tc.err == nil {
				var verrs errors.ValidationErrors
				require.True(t, errors.As(err, &verrs), "conflicting kinds must be reported as validation errors")
			} else {
				require.ErrorIs(t, err, tc.err, "expected the cause of the rejection")
			}

			var statusErr *errors.StatusError
			require.True(t, errors.As(err, &statusErr), "the error must carry an HTTP status")
			require.Equal(t, http.StatusBadRequest, statusErr.Code, "a query that cannot be parsed is a bad request")
			require.Equal(t, tc.reply, statusErr.Message, "the reply must explain why the query was rejected")
		})
	}
}

// Checks that data=false sends objects without their documents, that a missing or true
// data flag sends them, and that other values are rejected.
func TestParseNoData(t *testing.T) {
	tests := []struct {
		query  string
		noData bool
		err    error
	}{
		{query: "", noData: false},
		{query: "data=true", noData: false},
		{query: "data=1", noData: false},
		{query: "data=false", noData: true},
		{query: "data=F", noData: true},
		{query: "data=", noData: false},
		{query: "data=maybe", err: errors.ErrInvalidDataFlag},
	}

	for _, tc := range tests {
		t.Run(tc.query, func(t *testing.T) {
			query, err := url.ParseQuery(tc.query)
			require.NoError(t, err, "could not parse the query")

			noData, err := options.ParseNoData(query)
			if tc.err != nil {
				require.ErrorIs(t, err, tc.err, "expected the flag to be rejected")
				return
			}

			require.NoError(t, err, "expected the flag to be parsed")
			require.Equal(t, tc.noData, noData, "expected documents to be left out only for data=false")
		})
	}
}

// Checks that a match may set at most one of a value, a prefix, and a range, with
// either bound setting the range, and that the error names the fields that are set.
func TestMatchValidate(t *testing.T) {
	tests := []struct {
		name  string
		match options.Match
		err   string
	}{
		{"none", options.Match{}, ""},
		{"value", options.Match{Value: "US"}, ""},
		{"prefix", options.Match{Prefix: "U"}, ""},
		{"start", options.Match{Start: int64(1)}, ""},
		{"end", options.Match{End: int64(2)}, ""},
		{"range", options.Match{Start: int64(1), End: int64(2)}, ""},
		{"value and prefix", options.Match{Value: "US", Prefix: "U"}, "specify only one of value or prefix: at most one of these fields may be specified"},
		{"value and end", options.Match{Value: "US", End: "V"}, "specify only one of value or end: at most one of these fields may be specified"},
		{"prefix and range", options.Match{Prefix: "U", Start: "A", End: "V"}, "specify only one of prefix or start: at most one of these fields may be specified"},
		{"all", options.Match{Value: "US", Prefix: "U", Start: "A"}, "specify only one of value, prefix, or start: at most one of these fields may be specified"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.match.Validate()
			if tc.err == "" {
				require.NoError(t, err, "a match with at most one kind set is valid")
				return
			}

			require.EqualError(t, err, tc.err, "the error must name the fields that are set")

			var verrs errors.ValidationErrors
			require.True(t, errors.As(err, &verrs), "the error must be a validation error so that it can be sent with field details")
			require.Len(t, verrs, 1, "conflicting kinds are reported as one field error")
		})
	}
}

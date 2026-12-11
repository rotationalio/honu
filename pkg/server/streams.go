package server

import (
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"time"

	"go.rtnl.ai/honu/pkg/api/v1"
	"go.rtnl.ai/honu/pkg/errors"
	"go.rtnl.ai/honu/pkg/lani"
	"go.rtnl.ai/honu/pkg/logger"
	"go.rtnl.ai/honu/pkg/metadata"
	"go.rtnl.ai/honu/pkg/mime"
	"go.rtnl.ai/honu/pkg/server/render"
	"go.rtnl.ai/honu/pkg/server/response"
	"go.rtnl.ai/honu/pkg/store"
	"go.rtnl.ai/honu/pkg/store/iterator"
	"go.rtnl.ai/honu/pkg/store/object"
	"go.rtnl.ai/honu/pkg/store/options"
	"go.rtnl.ai/ulid"
)

//===========================================================================
// Streamed Lists
//===========================================================================

// ListObjects streams the latest version of each object in the collection, in object
// ID order (see streamObjects for the format of the stream). By default only live
// objects are listed; the query can include deleted objects (tombstones=true) and
// destroyed objects (destroyed=true, which also includes deleted objects), and can
// begin the list at an object ID (start=ID).
func (s *Server) ListObjects(w http.ResponseWriter, r *http.Request) (err error) {
	var stream *streamWriter
	if stream, err = s.newStream(w, r); err != nil {
		return err
	}

	var opts *options.ListOptions
	if opts, err = parseListOptions(r); err != nil {
		return err
	}

	return s.db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}
		return stream.objects(r, c.List(opts))
	})
}

// ObjectVersions streams every stored version of an object, from the newest to the
// oldest, including tombstones and destroy markers (see streamObjects for the format
// of the stream). The reply is 404 if the object has never been stored.
func (s *Server) ObjectVersions(w http.ResponseWriter, r *http.Request) (err error) {
	var stream *streamWriter
	if stream, err = s.newStream(w, r); err != nil {
		return err
	}

	var id ulid.ULID
	if id, err = object.ParseID(r.PathValue("objectID")); err != nil {
		return err
	}

	return s.db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		// The versions of an object that was never stored are an empty iterator, so the
		// object is checked first to reply with 404 instead of an empty stream.
		if !c.Has(id) {
			return errors.ErrNotFound
		}
		return stream.objects(r, c.Versions(id))
	})
}

// CountObjects replies with the number of live objects in the collection.
func (s *Server) CountObjects(w http.ResponseWriter, r *http.Request) (err error) {
	var count uint64
	if count, err = s.countObjects(r); err != nil {
		return err
	}
	return render.Negotiate(r).Render(http.StatusOK, w, &api.CountReply{Count: count})
}

// Returns the number of live objects in the collection in the path of the request.
func (s *Server) countObjects(r *http.Request) (count uint64, err error) {
	err = s.db.View(func(tx *store.Tx) (err error) {
		var c *store.Collection
		if c, err = s.collection(tx, r); err != nil {
			return err
		}

		count, err = c.Count()
		return err
	})
	return count, err
}

// Parses the options of an object list from the query of the request.
func parseListOptions(r *http.Request) (opts *options.ListOptions, err error) {
	query := r.URL.Query()
	opts = &options.ListOptions{}

	if start := query.Get("start"); start != "" {
		if opts.Start, err = object.ParseID(start); err != nil {
			return nil, err
		}
	}

	flags := []struct {
		name  string
		value *bool
	}{
		{name: "tombstones", value: &opts.IncludeTombstones},
		{name: "destroyed", value: &opts.IncludeDestroyed},
	}

	for _, flag := range flags {
		if value := query.Get(flag.name); value != "" {
			var perr error
			if *flag.value, perr = strconv.ParseBool(value); perr != nil {
				return nil, errors.ErrInvalidListFlag
			}
		}
	}
	return opts, nil
}

//===========================================================================
// Stream Writer
//===========================================================================

// A streamWriter writes a list of stored objects as a stream, in one of two formats
// negotiated from the Accept header of the request (see newStream):
//
//   - application/honu+lani: each frame is a one byte kind (api.FrameObject or
//     api.FrameStatus) followed by a lani frame. An object frame is the stored object,
//     its metadata and its document, as it is written in the database; the status frame
//     is an api.StreamStatus.
//   - application/json: newline-delimited JSON, one jsonFrame per line. An object line
//     is {"object":{"metadata":{…},"data":"…"}}, with the document in base64, and the
//     status line is {"status":{…}}.
//
// Every stream ends with one status frame, whose code is 200 if every object was sent
// or the status of the error that ended the stream early, so a client can tell a
// complete stream from one that was cut short.
//
// Each frame is flushed as it is written, and the write deadline is extended before
// each frame, so the stream runs as long as the client keeps reading it and is cut off
// if a single write stalls for longer than the write timeout. The stream is written in
// a read transaction, which is released when the stream ends or is cut off.
type streamWriter struct {
	w       http.ResponseWriter
	rc      *http.ResponseController
	lani    bool
	enc     *json.Encoder
	timeout time.Duration
	count   uint64
}

// A line of a newline-delimited JSON stream; one of Object or Status is set.
type jsonFrame struct {
	Object *jsonObject       `json:"object,omitempty"`
	Status *api.StreamStatus `json:"status,omitempty"`
}

// An object version in a newline-delimited JSON stream; the document is in base64.
type jsonObject struct {
	Metadata *metadata.Metadata `json:"metadata"`
	Data     []byte             `json:"data"`
}

// Negotiates the format of a stream from the Accept header of the request: lani for
// application/honu+lani, and newline-delimited JSON for application/json, */*, or no
// Accept header. The first accepted type that can be streamed is used, and the reply is
// 406 if there is none. Nothing is written until the stream starts.
func (s *Server) newStream(w http.ResponseWriter, r *http.Request) (_ *streamWriter, err error) {
	stream := &streamWriter{w: w, rc: http.NewResponseController(w), timeout: s.conf.WriteTimeout}

	accepted := render.Accepted(r)
	if len(accepted) == 0 {
		stream.enc = json.NewEncoder(w)
		return stream, nil
	}

	for _, accept := range accepted {
		contentType, perr := mime.Parse(accept)
		if perr != nil {
			continue
		}

		switch contentType {
		case mime.HONU:
			stream.lani = true
			return stream, nil
		case mime.JSON, mime.ANY:
			stream.enc = json.NewEncoder(w)
			return stream, nil
		}
	}
	return nil, errors.ErrStreamNotAcceptable
}

// Writes each object of the iterator and the final status frame, and releases the
// iterator. A HEAD request receives the headers of the stream without iterating.
//
// An error of the iterator, or an object that cannot be decoded, ends the stream with
// its status in the status frame (see fail). An error writing to the client (such as a
// closed connection or a stalled write) is returned without a status frame.
func (s *streamWriter) objects(r *http.Request, iter iterator.Iterator) (err error) {
	defer iter.Release()
	s.start()

	if r.Method == http.MethodHead {
		return nil
	}

	for iter.Next() {
		if err = s.object(iter.Object()); err != nil {
			return err
		}
	}

	if err = iter.Error(); err != nil {
		return s.fail(err)
	}

	return s.status(http.StatusOK, "")
}

// Ends the stream early with the status of the error in the status frame, and returns
// the error so that the handler logs it. The message of an error that is not a status
// error is not sent to the client.
func (s *streamWriter) fail(err error) error {
	var statusError *api.StatusError
	if !errors.As(err, &statusError) {
		statusError = errors.ErrInternal
	}

	if serr := s.status(statusError.Code, statusError.Reply.Error); serr != nil {
		logger.Warn("could not write the status of a failed stream", slog.Int("code", statusError.Code), logger.Err(serr))
	}
	return err
}

// Writes the headers of the stream with a 200 status.
func (s *streamWriter) start() {
	if s.lani {
		s.w.Header().Set(render.ContentType, laniContentType)
	} else {
		s.w.Header().Set(render.ContentType, mime.JSON.ContentType())
	}
	s.w.WriteHeader(http.StatusOK)
}

// Writes a stored object as an object frame. In JSON, an object that cannot be decoded
// ends the stream (see fail); in lani, the object is written as it is stored.
func (s *streamWriter) object(obj object.Object) (err error) {
	var frame *jsonObject
	if !s.lani {
		frame = &jsonObject{}
		if frame.Metadata, err = obj.Metadata(); err != nil {
			return s.fail(fmt.Errorf("could not decode a streamed object: %w", err))
		}
		if frame.Data, err = obj.Data(); err != nil {
			return s.fail(fmt.Errorf("could not decode a streamed object: %w", err))
		}
	}

	if err = s.extend(); err != nil {
		return err
	}

	if s.lani {
		if _, err = s.w.Write([]byte{api.FrameObject}); err != nil {
			return err
		}
		if _, err = lani.WriteFrame(s.w, obj); err != nil {
			return err
		}
	} else {
		if err = s.enc.Encode(&jsonFrame{Object: frame}); err != nil {
			return err
		}
	}

	s.count++
	return s.rc.Flush()
}

// Writes the final status frame of the stream with the number of objects sent.
func (s *streamWriter) status(code int, message string) (err error) {
	if err = s.extend(); err != nil {
		return err
	}

	status := &api.StreamStatus{Code: code, Message: message, Count: s.count}
	if s.lani {
		if _, err = s.w.Write([]byte{api.FrameStatus}); err != nil {
			return err
		}
		if _, err = lani.WriteTo(s.w, status); err != nil {
			return err
		}
	} else {
		if err = s.enc.Encode(&jsonFrame{Status: status}); err != nil {
			return err
		}
	}
	return s.rc.Flush()
}

// Extends the write deadline by the write timeout before a frame is written. A server
// without a write timeout has no deadline to extend, and a response writer that cannot
// set a deadline (such as a test recorder) streams without one.
func (s *streamWriter) extend() (err error) {
	if s.timeout <= 0 {
		return nil
	}

	if err = response.ExtendWriteDeadline(s.w, s.timeout); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return err
	}
	return nil
}

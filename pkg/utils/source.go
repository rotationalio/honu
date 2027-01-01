package utils

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"go.rtnl.ai/honu/pkg/errors"
)

// OpenSource opens the data at the location for reading: an http or https URL, the
// path of a file, or "-" for stdin. ctx cancels a request and the reading of its reply.
// The caller must close the reader.
//
// Errors do not include the query or the user information of a URL, which can hold
// credentials, such as those of a presigned URL.
func OpenSource(ctx context.Context, location string, stdin io.Reader) (_ io.ReadCloser, err error) {
	if location == "-" {
		return io.NopCloser(stdin), nil
	}

	lower := strings.ToLower(location)
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return os.Open(location)
	}

	var req *http.Request
	if req, err = http.NewRequestWithContext(ctx, http.MethodGet, location, nil); err != nil {
		// The error holds the URL, so it is not wrapped.
		return nil, ErrSourceURL
	}

	redacted := *req.URL
	redacted.User, redacted.RawQuery, redacted.Fragment = nil, "", ""

	var rep *http.Response
	if rep, err = http.DefaultClient.Do(req); err != nil {
		if uerr, ok := errors.AsType[*url.Error](err); ok {
			err = uerr.Err
		}
		return nil, fmt.Errorf("could not get %s: %w", redacted.String(), err)
	}

	if rep.StatusCode != http.StatusOK {
		rep.Body.Close()
		return nil, fmt.Errorf("could not get %s: %w %s", redacted.String(), ErrSourceStatus, rep.Status)
	}
	return rep.Body, nil
}

package utils

import "go.rtnl.ai/honu/pkg/errors"

var (
	// ErrSourceStatus is returned when a server does not reply 200 to a request for a
	// source.
	ErrSourceStatus = errors.New("unexpected status")

	// ErrSourceURL is returned when a source is not a URL that can be requested.
	ErrSourceURL = errors.New("could not create the request: the URL is not valid")
)

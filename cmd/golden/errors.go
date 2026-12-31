package main

import "go.rtnl.ai/honu/pkg/errors"

var (
	errUnknownFormat      = errors.New("unknown format")
	errUnexpectedArgument = errors.New("unexpected argument")
)

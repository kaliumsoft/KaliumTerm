package main

import "errors"

var errPTYUnavailable = errors.New("pseudoterminal support is unavailable")

const (
	defaultPTYRows = 24
	defaultPTYCols = 80
)

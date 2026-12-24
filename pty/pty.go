package pty

import "errors"

var ErrUnavailable = errors.New("pseudoterminal support is unavailable")

const (
	defaultPTYRows = 24
	defaultPTYCols = 80
)

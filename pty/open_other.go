//go:build !windows && !linux && !darwin

package pty

import (
	"context"
	"io"
)

func OpenWithEnv(context.Context, string, []string, []string, string, io.Writer) (io.WriteCloser, func() error, error) {
	return nil, nil, ErrUnavailable
}

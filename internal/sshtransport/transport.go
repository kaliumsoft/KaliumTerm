// Package sshtransport defines the connection boundary used by terminals and Files.
package sshtransport

import (
	"context"
	"io"
)

// The context owns the connection, including opening and authentication.
type Backend interface {
	Terminal(context.Context, Options, io.Writer) (Terminal, error)
	SFTP(context.Context, Options, io.Writer) (io.ReadWriteCloser, error)
	Forward(context.Context, Options, io.Writer) (Terminal, error)
}

type Terminal interface {
	io.WriteCloser
	Resize(rows, cols uint16) error
	Wait() error
}

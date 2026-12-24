package sshtransport

import (
	"context"
	"errors"
)

type Kind string

const (
	Network        Kind = "SSH network failure"
	Authentication Kind = "SSH authentication failed"
	HostKey        Kind = "SSH host verification failed"
	Unsupported    Kind = "Unsupported SSH configuration"
	Canceled       Kind = "SSH connection canceled"
)

type Error struct {
	Kind Kind
	Err  error
}

func (e *Error) Error() string { return string(e.Kind) + ": " + e.Err.Error() }
func (e *Error) Unwrap() error { return e.Err }
func Failure(kind Kind, err error) error {
	if errors.Is(err, context.Canceled) {
		kind = Canceled
	}
	return &Error{kind, err}
}
func Retryable(err error) bool {
	var e *Error
	return errors.As(err, &e) && e.Kind == Network
}

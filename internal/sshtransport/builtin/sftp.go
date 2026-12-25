package builtin

import (
	"context"

	"io"

	tr "kaliumterm/internal/sshtransport"
)

var _ tr.Backend = Backend{}

type subsystem struct {
	io.Reader
	io.WriteCloser
}

func (b Backend) SFTP(ctx context.Context, o tr.Options, _ io.Writer) (io.ReadWriteCloser, error) {
	t, err := b.open(ctx, o)
	if err != nil {
		return nil, err
	}
	return openSubsystem(t)
}
func openSubsystem(t *terminal) (io.ReadWriteCloser, error) {
	out, err := t.session.StdoutPipe()
	if err == nil {
		err = t.session.RequestSubsystem("sftp")
	}
	if err != nil {
		t.Close()
		return nil, tr.Failure(tr.Unsupported, err)
	}
	return subsystem{out, t}, nil
}

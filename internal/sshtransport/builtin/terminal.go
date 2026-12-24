package builtin

import (
	"cmp"
	"context"
	"errors"
	"io"
	"time"

	"golang.org/x/crypto/ssh"
	tr "kyroterm/internal/sshtransport"
)

type terminal struct {
	io.WriteCloser
	session *ssh.Session
	client  *ssh.Client
	stop    func() bool
}

func (b Backend) open(ctx context.Context, o tr.Options) (*terminal, error) {
	c, err := b.Dial(ctx, o)
	if err != nil {
		return nil, err
	}
	stop := context.AfterFunc(ctx, func() { c.Close() })
	timer := time.AfterFunc(cmp.Or(o.Timeout, 10*time.Second), func() { c.Close() })
	defer timer.Stop()
	s, err := c.NewSession()
	if err != nil {
		stop()
		c.Close()
		return nil, tr.Failure(tr.Unsupported, err)
	}
	input, err := s.StdinPipe()
	if err != nil {
		stop()
		c.Close()
		return nil, err
	}
	if o.Keepalive > 0 {
		go keepalive(c, o.Keepalive)
	}
	return &terminal{input, s, c, stop}, nil
}

func keepalive(c *ssh.Client, interval time.Duration) {
	done := make(chan struct{})
	go func() { c.Wait(); close(done) }()
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-done:
			return
		case <-ticker.C:
			timer := time.AfterFunc(3*interval, func() { c.Close() })
			_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)
			timer.Stop()
			if err != nil {
				c.Close()
				return
			}
		}
	}
}

func (b Backend) Terminal(ctx context.Context, o tr.Options, out io.Writer) (tr.Terminal, error) {
	t, err := b.open(ctx, o)
	if err != nil {
		return nil, err
	}
	b.state("Opening terminal")
	timer := time.AfterFunc(cmp.Or(o.Timeout, 10*time.Second), func() { t.Close() })
	defer timer.Stop()
	s := t.session
	s.Stdout, s.Stderr = out, out
	if err = s.RequestPty(cmp.Or(o.Term, "xterm-256color"), 24, 80, ssh.TerminalModes{}); err == nil {
		err = s.Shell()
	}
	if err != nil {
		t.Close()
		return nil, tr.Failure(tr.Unsupported, err)
	}
	b.state("Connected")
	return t, nil
}

func (t *terminal) Resize(rows, cols uint16) error {
	return t.session.WindowChange(int(rows), int(cols))
}
func (t *terminal) Close() error { t.stop(); return t.client.Close() }
func (t *terminal) Wait() error {
	defer t.Close()
	err := t.session.Wait()
	var status *ssh.ExitError
	if err != nil && !errors.As(err, &status) {
		return tr.Failure(tr.Network, err)
	}
	return err
}

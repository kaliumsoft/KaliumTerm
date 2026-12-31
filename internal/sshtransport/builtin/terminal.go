package builtin

import (
	"cmp"
	"context"
	"errors"
	"io"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	tr "kaliumterm/internal/sshtransport"

	"kaliumterm/i18n"
)

type terminal struct {
	io.WriteCloser
	session   *ssh.Session
	owner     *connection
	closeOnce func()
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
	if !stop() {
		c.Close()
		return nil, ctx.Err()
	}
	return (&connection{client: c, refs: 1}).channel(ctx, s, input), nil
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
	b.state(i18n.K("Opening terminal"))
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
	b.state(i18n.K("Connected"))
	return t, nil
}

func (t *terminal) Resize(rows, cols uint16) error {
	return t.session.WindowChange(int(rows), int(cols))
}
func (t *terminal) Close() error { t.closeOnce(); return nil }
func (t *terminal) Wait() error {
	defer t.Close()
	err := t.session.Wait()
	var status *ssh.ExitError
	if err != nil && !errors.As(err, &status) {
		return tr.Failure(tr.Network, err)
	}
	return err
}

// A terminal and its Files channels hold separate leases on one SSH connection.
type connection struct {
	mu     sync.Mutex
	client *ssh.Client
	refs   int
}

func (c *connection) release() {
	c.mu.Lock()
	c.refs--
	last := c.refs == 0
	c.mu.Unlock()
	if last {
		c.client.Close()
	}
}
func (c *connection) channel(ctx context.Context, s *ssh.Session, in io.WriteCloser) *terminal {
	closeChannel := sync.OnceFunc(func() { c.release(); s.Close() })
	stop := context.AfterFunc(ctx, closeChannel)
	return &terminal{WriteCloser: in, session: s, owner: c, closeOnce: func() { stop(); closeChannel() }}
}

func (t *terminal) OpenFiles(ctx context.Context) (io.ReadWriteCloser, error) {
	c := t.owner
	c.mu.Lock()
	if c.refs == 0 {
		c.mu.Unlock()
		return nil, io.ErrClosedPipe
	}
	c.refs++
	c.mu.Unlock()
	s, err := c.client.NewSession()
	if err != nil {
		c.release()
		return nil, err
	}
	in, err := s.StdinPipe()
	if err != nil {
		c.release()
		s.Close()
		return nil, err
	}
	return openSubsystem(c.channel(ctx, s, in))
}

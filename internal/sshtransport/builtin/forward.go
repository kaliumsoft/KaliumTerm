package builtin

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	tr "kaliumterm/internal/sshtransport"

	"kaliumterm/i18n"
)

type forward struct {
	cancel context.CancelFunc
	done   chan error
}

func (f *forward) Resize(uint16, uint16) error { return nil }
func (f *forward) Write(p []byte) (int, error) {
	if bytes.IndexByte(p, 3) >= 0 {
		f.cancel()
	}
	return len(p), nil
}
func (f *forward) Close() error { f.cancel(); return nil }
func (f *forward) Wait() error  { return <-f.done }

func (b Backend) Forward(parent context.Context, o tr.Options, out io.Writer) (tr.Terminal, error) {
	rule := o.Rule
	if rule == nil || (rule.Kind != "local" && rule.Kind != "remote" && rule.Kind != "dynamic") {
		return nil, tr.Failure(tr.Unsupported, errors.New("select System OpenSSH for this forwarding type"))
	}
	host, _, err := net.SplitHostPort(rule.Bind)
	if err != nil || host == "" {
		return nil, tr.Failure(tr.Unsupported, errors.New("provide a bind address"))
	}
	client, err := b.Dial(parent, o)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(parent)
	context.AfterFunc(ctx, func() { client.Close() })
	timeout := cmp.Or(o.Timeout, 10*time.Second)
	timer := time.AfterFunc(timeout, cancel)
	var listener net.Listener
	dial := client.DialContext
	if rule.Kind == "remote" {
		listener, err = client.Listen("tcp", rule.Bind)
		dial = (&net.Dialer{}).DialContext
	} else {
		listener, err = (&net.ListenConfig{}).Listen(ctx, "tcp", rule.Bind)
	}
	timer.Stop()
	if err != nil {
		cancel()
		return nil, tr.Failure(tr.Unsupported, fmt.Errorf("cannot listen on %s: %w", rule.Bind, err))
	}
	go func() { client.Wait(); listener.Close() }()
	if o.Keepalive > 0 {
		go keepalive(client, o.Keepalive)
	}
	f := &forward{cancel: cancel, done: make(chan error, 1)}
	b.state(i18n.K("Connected"))
	fmt.Fprintf(out, "Listening on %s (Ctrl+C to stop)\r\n", rule.Bind)
	go func() {
		defer cancel()
		for {
			conn, err := listener.Accept()
			if err != nil {
				if ctx.Err() != nil {
					f.done <- nil
					return
				}
				f.done <- tr.Failure(tr.Network, err)
				return
			}
			go relay(ctx, conn, *rule, dial, timeout)
		}
	}()
	return f, nil
}

func relay(ctx context.Context, in net.Conn, rule tr.Forward, dial func(context.Context, string, string) (net.Conn, error), timeout time.Duration) {
	defer in.Close()
	stop := context.AfterFunc(ctx, func() { in.Close() })
	defer stop()
	dest := rule.Destination
	if rule.Kind == "dynamic" {
		if err := in.SetDeadline(time.Now().Add(timeout)); err != nil {
			return
		}
		var err error
		dest, err = socksDestination(in)
		if err != nil {
			return
		}
	}
	opening, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	out, err := dial(opening, "tcp", dest)
	if rule.Kind == "dynamic" {
		if err != nil {
			socksReply(in, 5)
			return
		}
		if socksReply(in, 0) != nil || in.SetDeadline(time.Time{}) != nil {
			out.Close()
			return
		}
	}
	if err != nil {
		return
	}
	cancel()
	defer out.Close()
	stopOut := context.AfterFunc(ctx, func() { out.Close() })
	defer stopOut()
	done := make(chan struct{})
	copyStream := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok && err == nil {
			half.CloseWrite()
		} else {
			dst.Close()
		}
	}
	go func() { defer close(done); copyStream(out, in) }()
	copyStream(in, out)
	<-done
}

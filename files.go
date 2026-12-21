package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"sync"
	"time"
)

// lastOutput keeps the end of what a program wrote.
type lastOutput []byte

func (o *lastOutput) Write(p []byte) (int, error) {
	*o = append(*o, p...)
	if excess := len(*o) - 4096; excess > 0 {
		*o = append(lastOutput(nil), (*o)[excess:]...)
	}
	return len(p), nil
}

// String is the last lines, where ssh says why it failed, below any banner.
func (o *lastOutput) String() string {
	lines := strings.FieldsFunc(string(*o), func(r rune) bool { return r == '\n' || r == '\r' })
	return strings.Join(lines[max(0, len(lines)-3):], "; ")
}

type sftpWire struct {
	io.Reader
	io.Writer
}

// sftpIdleTimeout ends a connection that the server answers nothing on for
// this long, and one left unused for as long.
const sftpIdleTimeout = 2 * time.Minute

// fileSession is the SFTP connection of one Files dialog, over the system's
// ssh. It connects on first use, stays open between operations so that each
// does not log in again, connects again after it failed or idled out, and
// ends with Close.
type fileSession struct {
	w      *workspace
	target fileTarget
	ctx    context.Context
	cancel context.CancelFunc
	mu     sync.Mutex
	conn   *fileConn
	// secrets are passwords that logged in before, by ssh's prompt.
	secrets map[string]string
	// ask asks the user to answer ssh's prompt, again if an answer was
	// refused. Without it, or with ok false, the login ends.
	ask func(ctx context.Context, prompt string, again bool) (secret string, ok bool)
}

type fileConn struct {
	client *sftpClient
	idle   *time.Timer
	stop   context.CancelFunc
}

func (w *workspace) newFileSession(ctx context.Context, target fileTarget) *fileSession {
	ctx, cancel := context.WithCancel(ctx)
	return &fileSession{w: w, target: target, ctx: ctx, cancel: cancel}
}

// Close ends the connection and the operations using it.
func (f *fileSession) Close() { f.cancel() }

func (f *fileSession) connect() (*fileConn, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conn != nil && !f.conn.client.broken() {
		return f.conn, nil
	}
	options, err := f.w.prepareFileTarget(f.target)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(f.ctx)
	conn := &fileConn{stop: stop}
	conn.idle = time.AfterFunc(sftpIdleTimeout, func() { f.drop(conn) })
	args := []string{"-T", "-s", "-o", "BatchMode=no", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, options.sshArgs...), "--", options.Destination, "sftp")
	fail := func(err error) (*fileConn, error) {
		conn.idle.Stop()
		stop()
		return nil, err
	}
	login := &fileLogin{f: f, conn: conn, options: options, tried: map[string][]string{}}
	env, err := serveAskpass(ctx, func(prompt string) (string, bool) { return login.answer(ctx, prompt) })
	if err != nil {
		return fail(err)
	}
	options.credentials = [3]string{} // login answers with them
	cmd, cleanup, err := processCommand(ctx, "ssh", args, options)
	if err != nil {
		return fail(err)
	}
	cmd.Env = append(cmd.Environ(), env...)
	input, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return fail(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cleanup()
		return fail(err)
	}
	var problem lastOutput
	cmd.Stderr = &problem
	if err := cmd.Start(); err != nil {
		cleanup()
		return fail(err)
	}
	ended := make(chan struct{})
	// Every way the connection ends cancels ctx, which stops ssh.
	go func() {
		<-ctx.Done()
		_ = input.Close()
		_ = cmd.Wait()
		cleanup()
		close(ended)
	}()
	client, err := newSFTPClient(sftpWire{output, input})
	if err != nil {
		stop()
		<-ended // ssh's own message is complete only once it ended
		if login.wasCanceled() {
			return fail(errLoginCanceled)
		}
		if reason := problem.String(); reason != "" {
			err = errors.New(reason)
		}
		return fail(fmt.Errorf("Could not open the SSH file subsystem: %w", err))
	}
	login.remember()
	client.onProgress = func() { conn.idle.Reset(sftpIdleTimeout) }
	conn.client, f.conn = client, conn
	return conn, nil
}

var errLoginCanceled = errors.New("Login canceled. Refresh to try again")

// fileLogin answers what ssh asks while one connection logs in.
type fileLogin struct {
	f        *fileSession
	conn     *fileConn
	options  sessionOptions
	mu       sync.Mutex
	tried    map[string][]string // answers given, by prompt
	canceled bool
}

// answer tries what logged in before, then the saved credentials, each once,
// and then asks the user.
func (l *fileLogin) answer(ctx context.Context, prompt string) (string, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() != nil {
		return "", false
	}
	known := []string{l.f.secrets[prompt]}
	c := l.options.credentials
	for _, id := range askpassIDs(prompt, l.options.Destination, l.options.keyPath, c[0], c[1], c[2]) {
		if id != "" {
			secret, _ := getCredential(id)
			known = append(known, secret)
		}
	}
	for _, secret := range known {
		if secret != "" && !slices.Contains(l.tried[prompt], secret) {
			l.tried[prompt] = append(l.tried[prompt], secret)
			return secret, true
		}
	}
	if l.f.ask != nil {
		l.conn.idle.Stop() // the user may take a while
		secret, ok := l.f.ask(ctx, prompt, len(l.tried[prompt]) > 0)
		if ok {
			l.conn.idle.Reset(sftpIdleTimeout)
			l.tried[prompt] = append(l.tried[prompt], secret)
			return secret, true
		}
	}
	// ssh would ask again after no answer.
	l.canceled = ctx.Err() == nil
	l.conn.stop()
	return "", false
}

func (l *fileLogin) wasCanceled() bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.canceled
}

// remember keeps the answers that logged in, to connect again with.
func (l *fileLogin) remember() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for prompt, tried := range l.tried {
		if reusable(prompt) {
			if l.f.secrets == nil {
				l.f.secrets = map[string]string{}
			}
			l.f.secrets[prompt] = tried[len(tried)-1]
		}
	}
}

func (f *fileSession) drop(c *fileConn) {
	// First, as connect holds the lock while it waits for a stalled server.
	c.idle.Stop()
	c.stop()
	f.mu.Lock()
	if f.conn == c {
		f.conn = nil
	}
	f.mu.Unlock()
}

// run does fn over the connection.
func (f *fileSession) run(remote string, fn func(*sftpClient) error) error {
	if !validRemotePath(remote) {
		return fmt.Errorf("Invalid remote path")
	}
	conn, err := f.connect()
	if err != nil {
		return err
	}
	conn.idle.Reset(sftpIdleTimeout)
	err = fn(conn.client)
	conn.idle.Reset(sftpIdleTimeout)
	if conn.client.broken() {
		f.drop(conn)
	}
	return err
}

// list resolves remote ("." when empty) and lists the folder.
func (f *fileSession) list(remote string) (current string, entries []sftpEntry, err error) {
	if remote == "" {
		remote = "."
	}
	err = f.run(remote, func(c *sftpClient) error {
		var err error
		if current, err = c.RealPath(remote); err != nil {
			return err
		}
		entries, err = c.List(current)
		return err
	})
	return current, entries, err
}

// download copies a file to dst and returns its permission bits.
func (f *fileSession) download(remote string, dst io.Writer) (mode uint32, err error) {
	err = f.run(remote, func(c *sftpClient) error {
		entry, err := c.Stat(remote)
		if err != nil {
			return err
		}
		if entry.IsDir {
			return errSelectFile
		}
		mode = entry.Mode & 0o777
		return c.Download(remote, dst)
	})
	return mode, err
}

func (f *fileSession) mkdir(remote string) error {
	return f.run(remote, func(c *sftpClient) error { return c.Mkdir(remote) })
}

func (f *fileSession) remove(remote string, directory bool) error {
	return f.run(remote, func(c *sftpClient) error { return c.Remove(remote, directory) })
}

func (f *fileSession) rename(remote, next string) error {
	if !validRemotePath(next) {
		return errInvalidDestination
	}
	return f.run(remote, func(c *sftpClient) error { return c.Rename(remote, next) })
}

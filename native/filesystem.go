package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"kaliumterm/i18n"
	"kaliumterm/internal/sshtransport"
	"maps"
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

// remoteClient is what a fileSession does over an SFTP or FTP connection.
type remoteClient interface {
	RealPath(name string) (string, error)
	List(dir string) ([]sftpEntry, error)
	Stat(name string) (sftpEntry, error)
	Lstat(name string) (sftpEntry, error)
	Mkdir(name string) error
	Remove(name string, directory bool) error
	Rename(name, next string) error
	SetMode(name string, mode uint32) error
	Download(name string, dst io.Writer) error
	Upload(name string, src io.Reader, mode uint32) error
}

// fileSession is the SFTP connection of one Files dialog, over SSH, or its
// FTP connections. It connects on first use, stays open between operations so that each
// does not log in again, connects again after it failed or idled out, and
// ends with Close.
type fileSession struct {
	challenge builtinPrompt
	w         *workspace
	target    fileTarget
	ctx       context.Context
	cancel    context.CancelFunc
	mu        sync.Mutex
	conn      *fileConn
	// secrets are passwords that logged in before, by ssh's prompt.
	secrets map[string]string
	// ask asks the user to answer ssh's prompt, again if an answer was
	// refused. Without it, or with ok false, the login ends.
	ask func(ctx context.Context, prompt string, again bool) (secret string, ok bool)
	// warn asks before a password goes over plain FTP; without it, none does.
	warn func(context.Context) bool
	ftp  ftpState // guarded by mu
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
	fail := func(err error) (*fileConn, error) {
		conn.idle.Stop()
		stop()
		return nil, err
	}
	if f.target.SessionID != "" && options.nativeSSH == nil {
		return fail(errors.New(i18n.T("SSH engine changed. Reopen Files from the saved host")))
	}
	if options.nativeSSH != nil {
		var ask builtinPrompt
		if f.ask != nil {
			ask = func(ctx context.Context, prompt string, again bool) (string, bool) {
				conn.idle.Stop()
				defer conn.idle.Reset(sftpIdleTimeout)
				return f.ask(ctx, prompt, again)
			}
		}
		b := f.w.builtinBackend(ask, f.challenge)
		var wire io.ReadWriteCloser
		if f.target.SessionID != "" {
			wire, err = f.w.sharedFiles(ctx, f.target, options)
		} else {
			wire, err = b.SFTP(ctx, *options.nativeSSH, io.Discard)
		}
		if err != nil {
			return fail(err)
		}
		client, err := newSFTPClient(wire)
		if err != nil {
			return fail(err)
		}
		client.onProgress = func() { conn.idle.Reset(sftpIdleTimeout) }
		conn.client, f.conn = client, conn
		return conn, nil
	}
	login := &fileLogin{f: f, conn: conn, options: options, tried: secretTries{}}
	options.askpass, err = serveAskpass(ctx, func(ask askpassRequest) (string, bool) { return login.answer(ctx, ask) })
	if err != nil {
		return fail(err)
	}
	var problem lastOutput
	wire, err := options.systemSSH("ssh", nil).SFTP(ctx, sshtransport.Options{}, &problem)
	if err != nil {
		return fail(err)
	}
	client, err := newSFTPClient(wire)
	if err != nil {
		stop()
		_ = wire.Close() // ssh's own message is complete only once it ended
		if login.wasCanceled() {
			return fail(errLoginCanceled)
		}
		if reason := problem.String(); reason != "" {
			err = errors.New(reason)
		}
		err = fmt.Errorf(i18n.T("Could not open the SSH file subsystem: %w"), err)
		if key, found := detectHostKeyProblem(problem); found {
			login.remember() // what logged in to the jump hosts
			options.typed = maps.Clone(f.secrets)
			err = &hostKeyError{err, key, options}
		}
		return fail(err)
	}
	login.remember()
	client.onProgress = func() { conn.idle.Reset(sftpIdleTimeout) }
	conn.client, f.conn = client, conn
	return conn, nil
}

// hostKeyError is a connection with options that ended on a host key.
type hostKeyError struct {
	error
	problem hostKeyProblem
	options sessionOptions
}

var errLoginCanceled = i18n.Error("Login canceled. Refresh to try again")

// fileLogin answers what ssh asks while one connection logs in.
type fileLogin struct {
	f        *fileSession
	conn     *fileConn
	options  sessionOptions
	mu       sync.Mutex
	tried    secretTries
	canceled bool
}

// answer tries what logged in before, then the saved credentials, each once,
// and then asks the user.
func (l *fileLogin) answer(ctx context.Context, ask askpassRequest) (string, bool) {
	key := ask.key()
	l.mu.Lock()
	defer l.mu.Unlock()
	if ctx.Err() != nil {
		return "", false
	}
	if secret, ok := l.tried.next(key, append([]string{l.f.secrets[key]}, l.options.savedSecrets(ask)...)); ok {
		return secret, true
	}
	if l.f.ask != nil {
		l.conn.idle.Stop() // the user may take a while
		secret, ok := l.f.ask(ctx, ask.Prompt, len(l.tried[key]) > 0)
		if ok {
			l.conn.idle.Reset(sftpIdleTimeout)
			l.tried[key] = append(l.tried[key], secret)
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
func (f *fileSession) run(remote string, fn func(remoteClient) error) error {
	if !validRemotePath(remote) {
		return errors.New(i18n.T("Invalid remote path"))
	}
	if f.target.FTP != "" {
		c, err := f.ftpConnect()
		if err != nil {
			return err
		}
		defer f.ftpDone(c)
		return fn(c)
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
	err = f.run(remote, func(c remoteClient) error {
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
func (f *fileSession) download(remote string, dst io.Writer, count func(int) error) (mode uint32, err error) {
	err = f.run(remote, func(c remoteClient) error {
		entry, err := c.Stat(remote)
		if err != nil {
			return err
		}
		if entry.IsDir {
			return errSelectFile
		}
		mode = entry.Mode & 0o777
		var received uint64
		err = c.Download(remote, countingWriter{dst, func(n int) error { received += uint64(n); return count(n) }})
		if err == nil && entry.sizeKnown && received != entry.Size {
			return fmt.Errorf(i18n.T("size mismatch: received %d bytes, expected %d. Destination unchanged"), received, entry.Size)
		}
		return err
	})
	return mode, err
}

func (f *fileSession) mkdir(remote string) error {
	return f.run(remote, func(c remoteClient) error { return c.Mkdir(remote) })
}

func (f *fileSession) remove(remote string, directory bool) error {
	return f.run(remote, func(c remoteClient) error { return c.Remove(remote, directory) })
}

func (f *fileSession) rename(remote, next string) error {
	if !validRemotePath(next) {
		return errInvalidDestination
	}
	return f.run(remote, func(c remoteClient) error { return c.Rename(remote, next) })
}

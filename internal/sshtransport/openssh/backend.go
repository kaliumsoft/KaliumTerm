package openssh

import (
	"bytes"
	"context"
	"errors"
	"io"
	"kaliumterm/internal/sshtransport"
	"kaliumterm/pty"
	"os/exec"
	"regexp"
	"slices"
)

type Backend struct {
	Command func(ctx context.Context, subsystem bool) (*exec.Cmd, func(), error)
}

var _ sshtransport.Backend = Backend{}

type process struct {
	io.WriteCloser
	wait func() error
}

func (p *process) Wait() error { return p.wait() }
func (p *process) Resize(rows, cols uint16) error {
	if target, ok := p.WriteCloser.(interface{ Resize(uint16, uint16) error }); ok {
		return target.Resize(rows, cols)
	}
	return nil
}
func (b Backend) Terminal(ctx context.Context, _ sshtransport.Options, out io.Writer) (sshtransport.Terminal, error) {
	return b.start(ctx, out, true)
}
func (b Backend) Forward(ctx context.Context, _ sshtransport.Options, out io.Writer) (sshtransport.Terminal, error) {
	return b.start(ctx, out, false)
}
func (b Backend) start(ctx context.Context, output io.Writer, interactive bool) (sshtransport.Terminal, error) {
	cmd, cleanup, err := b.Command(ctx, false)
	if err != nil {
		return nil, err
	}
	if interactive {
		input, wait, ptyErr := pty.OpenWithEnv(ctx, cmd.Path, cmd.Args[1:], cmd.Environ(), cmd.Dir, output)
		if ptyErr == nil {
			return &process{input, func() error { defer cleanup(); return wait() }}, nil
		}
		if !errors.Is(ptyErr, pty.ErrUnavailable) {
			cleanup()
			return nil, ptyErr
		}
	}
	cmd.Stdout, cmd.Stderr = output, output
	input, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		cleanup()
		return nil, err
	}
	return &process{input, func() error { defer cleanup(); return cmd.Wait() }}, nil
}

// loginArgs are the ssh arguments a connection and its jump hosts share.
// A forward has no terminal to ask in; a terminal session lets ssh ask for
// what was not saved.
func LoginArgs(forward, credentials bool) []string {
	batch := "no"
	if forward && !credentials {
		batch = "yes"
	}
	args := []string{"-o", "BatchMode=" + batch, "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10"}
	if forward {
		// Nobody can correct a refused password, so do not send it again.
		args = append(args, "-o", "NumberOfPasswordPrompts=1")
	}
	return args
}

// ForwardReady is the line ssh has the shell print once it has logged in and
// set up its forwards: ssh -N says nothing itself.
const ForwardReady = "KaliumTerm: port forwarding ready"

func Args(destination string, extra []string, forward, credentials bool) []string {
	args := LoginArgs(forward, credentials)
	if forward {
		args = append(args, "-N", "-o", "ExitOnForwardFailure=yes",
			"-o", "PermitLocalCommand=yes", "-o", "LocalCommand=echo "+ForwardReady,
			// A shared connection would keep the forward after this ssh stops,
			// and would not run LocalCommand.
			"-o", "ControlMaster=no", "-o", "ControlPath=none")
	} else {
		args = append(args, "-tt", "-e", "none", "-o", "ClearAllForwardings=yes")
	}
	return append(append(args, extra...), "--", destination)
}

// OpenSSH uses status 255 for several failures, including authentication
// and host key rejection. Check its transport diagnostics before retrying.
// They can follow a shell prompt on its line, and end in several \r.
var sshTransportFailure = regexp.MustCompile(`(?im)(?:(?:ssh: |kex_exchange_identification: |banner exchange: |client_loop: |read from remote host ).*(?:connection reset(?: by peer)?|connection refused|connection timed out|broken pipe|no route to host|network is unreachable|operation timed out|temporary failure in name resolution)|connection (?:to .* )?closed by remote host|(?:open|connect) failed: (?:connection refused|connection timed out|no route to host|network is unreachable)|connection timed out during banner exchange|connection to \S+ port [0-9]+ timed out|timeout, server .* not responding)\.?\r*$`)

// sshClosedEarly is a connection closed before the login was complete.
var sshClosedEarly = regexp.MustCompile(`(?im)connection (?:closed|reset) by \S+ port [0-9]+\r*$`)
var sshRejected = regexp.MustCompile(`(?im)^(?:host key verification failed|(?:\S+: )?permission denied \([^\r\n]+\))\.?\r*$`)

func Interrupted(err error, output []byte, sentSaved, connected bool) bool {
	var status interface{ ExitCode() int }
	if !errors.As(err, &status) || status.ExitCode() != 255 {
		return false
	}
	if sshRejected.Match(output) {
		return false
	}
	// A server that closed the connection after a wrong password would get
	// the same password again.
	if !connected && bytes.Contains(output, []byte("Permission denied, please try again")) {
		return false
	}
	// ssh's own message is at the end: at most two lines from a jump host's
	// ssh or about the close follow it, and KaliumTerm's own last line.
	lines := bytes.FieldsFunc(output, func(r rune) bool { return r == '\r' || r == '\n' })
	lines = slices.DeleteFunc(lines, func(line []byte) bool {
		// Without its jump host, ssh closes a connection to UNKNOWN; the
		// jump host's own message says why.
		return len(bytes.TrimSpace(line)) == 0 || bytes.Contains(line, []byte("UNKNOWN port"))
	})
	end := bytes.Join(lines[max(0, len(lines)-4):], []byte("\n"))
	return sshTransportFailure.Match(end) || (!sentSaved && sshClosedEarly.Match(end))
}

func SFTPArgs(destination string, extra []string) []string {
	args := []string{"-T", "-s", "-o", "BatchMode=no", "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, extra...), "--", destination, "sftp")
	return args
}

type stream struct {
	io.Reader
	io.Writer
	stop func()
}

func (s stream) Close() error { s.stop(); return nil }
func (b Backend) SFTP(parent context.Context, _ sshtransport.Options, problem io.Writer) (io.ReadWriteCloser, error) {
	ctx, cancel := context.WithCancel(parent)
	cmd, cleanup, err := b.Command(ctx, true)
	if err != nil {
		cancel()
		return nil, err
	}
	input, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		cancel()
		return nil, err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cleanup()
		cancel()
		return nil, err
	}

	cmd.Stderr = problem
	if err := cmd.Start(); err != nil {
		cleanup()
		cancel()
		return nil, err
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
	return stream{output, input, func() { cancel(); <-ended }}, nil
}

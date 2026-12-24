package native

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"kyroterm/console"
	"kyroterm/credential"
	"kyroterm/pty"
	"kyroterm/serial"
	"kyroterm/storage"
)

const outputLimit = 1024 * 1024

type session struct {
	info        sessionInfo
	mu          sync.Mutex
	inputMu     sync.Mutex
	cancel      context.CancelFunc
	input       io.WriteCloser
	output      []byte
	offset      int64
	closed      bool
	interrupted bool // the connection ended unexpectedly, set before done closes
	local       bool
	reconnect   sessionOptions
	// subscribers receive output as it arrives (sessionConn).
	subscribers map[*sessionConn]struct{}
	done        chan struct{} // closed after session shutdown and its final log write
	// sshProbe holds `ssh -G` arguments that resolve the host and jump hosts
	// an interactive SSH session connects to; nil for other sessions. It is
	// set before the session is published and never changes.
	sshProbe    []string
	prepared    sessionOptions // what an SSH session connects with; never changes either
	login       *sshLogin      // of an interactive SSH session; nil for other sessions
	sentSaved   atomic.Bool    // a saved secret answered ssh
	firstOutput chan struct{}  // closed on the first visible output from interactive SSH
}

type sessionInfo struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Latin1           bool   `json:"latin1"`
	SkipCloseConfirm bool   `json:"skip_close_confirm"`
	Interactive      bool   `json:"interactive"`
}

type sessionOptions struct {
	Destination      string `json:"destination"`
	Protocol         string `json:"protocol"`
	Address          string `json:"address"`
	Port             uint16 `json:"port"`
	Baud             int    `json:"baud"`
	HostID           string `json:"host_id"`
	RuleID           string `json:"rule_id"`
	title            string
	startup          string
	sshArgs          []string
	credentials      [3]string
	workspaceKeys    []storage.KnownHost
	serial           serial.Config
	termType         string
	latin1           bool
	skipCloseConfirm bool
	localShell       string
	keyPath          string
	telnetUser       string
	userPrompts      string // extra Telnet prompts, as in the settings
	passwordPrompts  string
	jumps            []sessionOptions  // the jump hosts, the first one connected to directly
	askpass          []string          // environment that has ssh ask this process for passwords
	typed            map[string]string // passwords typed before, by askpassRequest.key
	saveKeyTo        string            // a file to save the server's key in instead of checking it
}

// logins are the connection and its jump hosts, each a server to log in to.
func (options sessionOptions) logins() []sessionOptions {
	return append([]sessionOptions{options}, options.jumps...)
}

func (options sessionOptions) hasCredentials() bool {
	return slices.ContainsFunc(options.logins(), func(o sessionOptions) bool { return o.credentials != [3]string{} })
}

// loginArgs are the ssh arguments a connection and its jump hosts share.
// A forward has no terminal to ask in; a terminal session lets ssh ask for
// what was not saved.
func (options sessionOptions) loginArgs() []string {
	batch := "no"
	if options.RuleID != "" && !options.hasCredentials() {
		batch = "yes"
	}
	args := []string{"-o", "BatchMode=" + batch, "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10"}
	if options.RuleID != "" {
		// Nobody can correct a refused password, so do not send it again.
		args = append(args, "-o", "NumberOfPasswordPrompts=1")
	}
	return args
}

// probe holds the arguments of `ssh -G` for the destination.
func (options sessionOptions) probe() []string {
	return append(append([]string{"-G"}, options.sshArgs...), "--", options.Destination)
}

// destinationPattern takes the user names of directories too: CORP\jane and
// jane@corp.example. The host starts after the last @.
var destinationPattern = regexp.MustCompile(`^([[:alnum:]_][[:alnum:]_.\\+@-]*@)?([[:alnum:]_][[:alnum:]_.-]*|[[:xdigit:]]*:[[:xdigit:]]*:[[:xdigit:]:.]*)$`)

func (options sessionOptions) command() (string, []string, error) {
	if options.Destination != "" {
		if len(options.Destination) > 320 || !destinationPattern.MatchString(options.Destination) {
			return "", nil, fmt.Errorf("enter an SSH host, config alias, or user@host")
		}
		args := options.loginArgs()
		if options.RuleID != "" {
			args = append(args, "-N", "-o", "ExitOnForwardFailure=yes")
		} else {
			args = append(args, "-tt", "-e", "none", "-o", "ClearAllForwardings=yes")
		}
		return "ssh", append(append(args, options.sshArgs...), "--", options.Destination), nil
	}
	if options.localShell != "" {
		return options.localShell, nil, nil
	}
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/D", "/Q"}, nil
	}
	return cmp.Or(os.Getenv("SHELL"), "/bin/sh"), []string{"-i"}, nil
}

func (s *session) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.firstOutput != nil {
		select {
		case <-s.firstOutput:
		default:
			if len(bytes.TrimSpace(escapes.ReplaceAll(p, nil))) > 0 {
				close(s.firstOutput)
			}
		}
	}
	s.output = append(s.output, p...)
	// Trim only at twice the limit, so a full buffer is not shifted on every write.
	if excess := len(s.output) - outputLimit; len(s.output) > 2*outputLimit {
		copy(s.output, s.output[excess:])
		s.output = s.output[:outputLimit]
		s.offset += int64(excess)
	}
	for conn := range s.subscribers {
		conn.push(p)
	}
	return len(p), nil
}

type workspace struct {
	ctx      context.Context
	mu       sync.Mutex
	sessions map[string]*session
	store    *storage.Store
	pending  int
}

func processCommand(ctx context.Context, program string, args []string, options sessionOptions) (*exec.Cmd, func(), error) {
	path, cleanup := "", func() {}
	if len(options.workspaceKeys) != 0 && options.Destination != "" {
		var err error
		if path, cleanup, err = knownHostsFile(options.workspaceKeys); err != nil {
			return nil, nil, err
		}
	}
	args = append(options.knownHostsArgs(path), args...)
	var jumps string
	if len(options.jumps) > 0 {
		proxy, err := jumpCommand()
		if err == nil {
			jumps, err = options.jumpArgs(path)
		}
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		args = append([]string{"-o", "ProxyCommand=" + proxy}, args...)
	}
	cmd := console.HideWindow(exec.CommandContext(ctx, program, args...))
	if options.askpass != nil {
		cmd.Env = append(os.Environ(), options.askpass...)
	} else if options.Destination != "" {
		cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
	}
	if jumps != "" {
		cmd.Env = append(cmd.Environ(), jumpsEnv+"="+jumps)
	}
	if options.termType != "" {
		cmd.Env = append(cmd.Environ(), "TERM="+options.termType)
	}
	if dir, err := os.UserHomeDir(); err == nil {
		cmd.Dir = dir
	}
	cmd.WaitDelay = 2 * time.Second
	return cmd, cleanup, nil
}

func openProcess(ctx context.Context, program string, args []string, options sessionOptions, output io.Writer) (io.WriteCloser, func() error, error) {
	cmd, cleanup, err := processCommand(ctx, program, args, options)
	if err != nil {
		return nil, nil, err
	}
	if options.Destination != "" && options.RuleID == "" {
		input, wait, ptyErr := pty.OpenWithEnv(ctx, cmd.Path, cmd.Args[1:], cmd.Environ(), cmd.Dir, output)
		if ptyErr == nil {
			return input, func() error { defer cleanup(); return wait() }, nil
		}
		if !errors.Is(ptyErr, pty.ErrUnavailable) {
			cleanup()
			return nil, nil, ptyErr
		}
	}
	cmd.Stdout, cmd.Stderr = output, output
	input, err := cmd.StdinPipe()
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	if err := cmd.Start(); err != nil {
		cleanup()
		return nil, nil, err
	}
	return input, func() error { defer cleanup(); return cmd.Wait() }, nil
}

func (w *workspace) create(openCtx context.Context, options, request sessionOptions, replacing bool) (sessionInfo, error) {
	w.mu.Lock()
	limit := 24
	if replacing {
		limit++
	}
	if len(w.sessions)+w.pending >= limit {
		w.mu.Unlock()
		return sessionInfo{}, fmt.Errorf("session limit reached")
	}
	w.pending++
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		w.pending--
		w.mu.Unlock()
	}()
	id := storage.NewRecordID()
	ctx, cancel := context.WithCancel(w.ctx)
	stopOpening := context.AfterFunc(openCtx, cancel)
	title := options.title
	if title == "" {
		title = options.Destination
	}
	if title == "" {
		title = options.Address
	}
	if title == "" {
		title = "Local shell"
	}
	s := &session{info: sessionInfo{ID: id, Title: title, Latin1: options.latin1, SkipCloseConfirm: options.skipCloseConfirm}, cancel: cancel, local: options.Protocol == "" && options.Destination == "", reconnect: request, done: make(chan struct{})}
	s.info.Interactive = options.Protocol == "telnet" || options.Protocol == "serial" || (options.Destination != "" && options.RuleID == "")
	if options.Destination != "" && options.Protocol != "telnet" && options.Protocol != "serial" {
		s.sshProbe, s.prepared = options.probe(), options
	}
	if s.sshProbe != nil && s.info.Interactive {
		s.login = &sshLogin{}
		s.firstOutput = make(chan struct{})
	}
	var wait func() error
	var err error
	// The jump hosts' ssh processes have no terminal to ask in.
	if s.sshProbe != nil && (options.hasCredentials() || (s.login != nil && len(options.jumps) > 0)) {
		if options.askpass, err = serveAskpass(ctx, s.answerLogin(ctx, options)); err != nil {
			stopOpening()
			cancel()
			return sessionInfo{}, err
		}
	}
	switch options.Protocol {
	case "telnet":
		address := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(int(options.Port)))
		password, _ := credential.Get(options.credentials[0])
		s.input, wait, err = openTelnetWithOptions(ctx, address, s, telnetOptions{TerminalType: options.termType, Rows: 24, Cols: 80,
			Username: options.telnetUser, Password: password, UserPrompts: options.userPrompts, PasswordPrompts: options.passwordPrompts})
	case "serial":
		s.input, wait, err = serial.Open(ctx, options.serial, s)
	default:
		var program string
		var args []string
		program, args, err = options.command()
		if err == nil {
			if s.local {
				dir, _ := os.UserHomeDir()
				s.input, wait, err = pty.OpenWithEnv(ctx, program, args, append(os.Environ(), "TERM="+options.termType), dir, s)
				s.info.Interactive = err == nil
			}
			if !s.local || errors.Is(err, pty.ErrUnavailable) {
				s.input, wait, err = openProcess(ctx, program, args, options, s)
			}
		}
	}
	stopOpening()
	if err == nil {
		err = openCtx.Err()
		if err != nil {
			cancel()
			_ = wait()
		}
	}
	if err != nil {
		cancel()
		return sessionInfo{}, err
	}
	w.mu.Lock()
	w.sessions[id] = s
	w.mu.Unlock()
	begun := time.Now()
	started := begun.Format(time.RFC3339)
	go func() {
		defer close(s.done)
		err := wait()
		result := "Closed"
		if err != nil && ctx.Err() == nil {
			result = err.Error()
			fmt.Fprintln(s, "\nConnection ended:", result)
		}
		s.mu.Lock()
		s.closed = true
		s.interrupted = ctx.Err() == nil && connectionInterrupted(options, err, s.output, s.sentSaved.Load())
		// Longer than connecting takes: it was a session, not a failed try.
		failedTry := s.interrupted && time.Since(begun) < 30*time.Second
		for conn := range s.subscribers {
			conn.finish()
		}
		s.subscribers = nil
		s.mu.Unlock()
		cancel()
		if w.store != nil {
			if err := w.store.AddLog(storage.LogEntry{ID: id, Title: title, Target: options.Destination, Started: started, Ended: time.Now().Format(time.RFC3339), Result: result}, failedTry); err != nil {
				log.Print(err)
			}
		}
	}()
	if options.startup != "" {
		go func() {
			if s.login != nil && !s.waitLogin(options.askpass != nil) {
				return
			}
			s.inputMu.Lock()
			defer s.inputMu.Unlock()
			script := strings.ReplaceAll(options.startup, "\r\n", "\n")
			enter := "\n"
			if s.info.Interactive {
				enter = "\r"
				script = strings.ReplaceAll(script, "\n", enter)
			}
			_, _ = io.WriteString(s.input, script+enter)
		}()
	}
	return s.info, nil
}

// OpenSSH uses status 255 for several failures, including authentication
// and host key rejection. Check its transport diagnostics before retrying.
// They can follow a shell prompt on its line, and end in several \r.
var sshTransportFailure = regexp.MustCompile(`(?im)(?:(?:ssh: |kex_exchange_identification: |banner exchange: |client_loop: |read from remote host ).*(?:connection reset(?: by peer)?|connection refused|connection timed out|broken pipe|no route to host|network is unreachable|operation timed out|temporary failure in name resolution)|connection (?:to .* )?closed by remote host|(?:open|connect) failed: (?:connection refused|connection timed out|no route to host|network is unreachable)|connection timed out during banner exchange|connection to \S+ port [0-9]+ timed out|timeout, server .* not responding)\.?\r*$`)

// sshClosedEarly is a connection closed before the login was complete.
var sshClosedEarly = regexp.MustCompile(`(?im)connection (?:closed|reset) by \S+ port [0-9]+\r*$`)
var sshRejected = regexp.MustCompile(`(?im)^(?:host key verification failed|(?:\S+: )?permission denied \([^\r\n]+\))\.?\r*$`)

// connectionInterrupted reports whether to connect again. sentSaved is set
// when a saved secret answered ssh: closed early after that, it was likely
// refused, and must not be sent again and again.
func connectionInterrupted(options sessionOptions, err error, output []byte, sentSaved bool) bool {
	switch options.Protocol {
	case "telnet":
		return err != nil
	case "serial":
		// A serial device ending its stream without cancellation is a hangup.
		return true
	}
	if options.Destination == "" || err == nil {
		return false
	}
	var status interface{ ExitCode() int }
	if !errors.As(err, &status) || status.ExitCode() != 255 {
		return false
	}
	output = output[max(0, len(output)-loginLimit):]
	output = escapes.ReplaceAll(cursorMoves.ReplaceAll(output, []byte("\n")), nil)
	if sshRejected.Match(output) {
		return false
	}
	// A server that closed the connection after a wrong password would get
	// the same password again.
	if _, connected := loginState(output); !connected && bytes.Contains(output, []byte("Permission denied, please try again")) {
		return false
	}
	// ssh's own message is at the end: at most two lines from a jump host's
	// ssh or about the close follow it, and KyroTerm's own last line.
	lines := bytes.FieldsFunc(output, func(r rune) bool { return r == '\r' || r == '\n' })
	lines = slices.DeleteFunc(lines, func(line []byte) bool {
		// Without its jump host, ssh closes a connection to UNKNOWN; the
		// jump host's own message says why.
		return len(bytes.TrimSpace(line)) == 0 || bytes.Contains(line, []byte("UNKNOWN port"))
	})
	end := bytes.Join(lines[max(0, len(lines)-4):], []byte("\n"))
	return sshTransportFailure.Match(end) || (!sentSaved && sshClosedEarly.Match(end))
}

// waitSessions waits, up to limit, for the stopped sessions to end and write
// their logs.
func (w *workspace) waitSessions(limit time.Duration) {
	w.mu.Lock()
	var done []chan struct{}
	for _, s := range w.sessions {
		done = append(done, s.done)
	}
	w.mu.Unlock()
	timeout := time.After(limit)
	for _, d := range done {
		select {
		case <-d:
		case <-timeout:
			return
		}
	}
}

// keepLog also writes the program's errors, and the trace of a crash, to
// kyroterm.log in dir: the window's process has no terminal to show them.
func keepLog(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "kyroterm.log")
	flags := os.O_CREATE | os.O_WRONLY | os.O_APPEND
	if info, err := os.Stat(path); err == nil && info.Size() > 1<<20 {
		flags |= os.O_TRUNC
	}
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		return err
	}
	// The file first: a write to a missing stderr fails and ends the write.
	log.SetOutput(io.MultiWriter(file, os.Stderr))
	return debug.SetCrashOutput(file, debug.CrashOptions{})
}

var (
	appIcon     []byte
	licenseText string
)

// Run starts KyroTerm or handles a helper invocation.
func Run(version string, icon []byte, license string) {
	appVersion, appIcon, licenseText = version, icon, license
	if runAskpass() || runJump() {
		return
	}
	foreground := flag.Bool("foreground", false, "keep the terminal the app was started from until the app quits")
	flag.Parse()
	// The window runs in a process of its own, and the shell's prompt comes back.
	if !*foreground && detach(os.Args[1:]) {
		return
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	go removeStaleKnownHostsFiles()
	go removeStaleUpdates()
	store, err := storage.OpenStore(os.Getenv("KYROTERM_DATA"))
	if err != nil {
		reportStartupError("KyroTerm could not open its saved data", err)
		log.Fatal(err)
	}
	if err := keepLog(store.Dir()); err != nil {
		log.Print(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	if err := runNative(w, func() { stop(); w.waitSessions(5 * time.Second) }); err != nil {
		console.ShowFatalError("KyroTerm could not start", err.Error())
		log.Fatal(err)
	}
}

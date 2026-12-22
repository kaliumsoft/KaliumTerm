package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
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
	login       *sshLogin     // of an interactive SSH session; nil for other sessions
	firstOutput chan struct{} // closed on the first visible output from interactive SSH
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
	SFTP             bool   `json:"sftp"`
	title            string
	startup          string
	sshArgs          []string
	credentials      [3]string
	workspaceKeys    []KnownHost
	serial           serialConfig
	termType         string
	latin1           bool
	skipCloseConfirm bool
	localShell       string
	keyPath          string
}

var destinationPattern = regexp.MustCompile(`^([[:alnum:]_][[:alnum:]_.-]*@)?([[:alnum:]_][[:alnum:]_.-]*|\[[[:xdigit:]:.]+\])$`)

func (options sessionOptions) command() (string, []string, error) {
	if options.Destination != "" {
		if len(options.Destination) > 320 || !destinationPattern.MatchString(options.Destination) {
			return "", nil, fmt.Errorf("enter an SSH host, config alias, or user@host")
		}
		program := "ssh"
		// SFTP and forwards have no terminal to ask in; a terminal session
		// lets ssh ask for what was not saved.
		batch := "yes"
		if options.credentials != [3]string{} || (!options.SFTP && options.RuleID == "") {
			batch = "no"
		}
		args := []string{"-o", "BatchMode=" + batch, "-o", "StrictHostKeyChecking=yes", "-o", "ConnectTimeout=10"}
		switch {
		case options.SFTP:
			program = "sftp"
			args = append(args, "-b", "-", "-o", "ClearAllForwardings=yes")
		case options.RuleID != "":
			args = append(args, "-N", "-o", "ExitOnForwardFailure=yes")
		default:
			args = append(args, "-tt", "-e", "none", "-o", "ClearAllForwardings=yes")
		}
		return program, append(append(args, options.sshArgs...), "--", options.Destination), nil
	}
	if options.localShell != "" {
		return options.localShell, nil, nil
	}
	if runtime.GOOS == "windows" {
		return "cmd.exe", []string{"/D", "/Q"}, nil
	}
	return "/bin/sh", []string{"-i"}, nil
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
	store    *Store
	pending  int
}

func processCommand(ctx context.Context, program string, args []string, options sessionOptions) (*exec.Cmd, func(), error) {
	var removeKeys func()
	if len(options.workspaceKeys) != 0 && options.Destination != "" {
		path, cleanup, err := knownHostsFile(options.workspaceKeys)
		if err != nil {
			return nil, nil, err
		}
		removeKeys = cleanup
		value := "UserKnownHostsFile=\"" + sshPathOption(path) + "\""
		if options.hasPinnedHost() {
			args = append([]string{"-o", "GlobalKnownHostsFile=none"}, args...)
		} else {
			value += " ~/.ssh/known_hosts ~/.ssh/known_hosts2"
		}
		args = append([]string{"-o", value}, args...)
	}
	cleanup := func() {
		if removeKeys != nil {
			removeKeys()
		}
	}
	cmd := hideConsoleWindow(exec.CommandContext(ctx, program, args...))
	if options.credentials != [3]string{} {
		executable, err := os.Executable()
		if err != nil {
			cleanup()
			return nil, nil, err
		}
		cmd.Env = append(os.Environ(),
			"SSH_ASKPASS="+executable, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=kyroterm-local",
			"KYROTERM_ASKPASS_HOST="+options.credentials[0],
			"KYROTERM_ASKPASS_IDENTITY="+options.credentials[1],
			"KYROTERM_ASKPASS_KEY="+options.credentials[2],
			"KYROTERM_ASKPASS_DESTINATION="+options.Destination,
			"KYROTERM_ASKPASS_KEY_PATH="+options.keyPath,
		)
	} else if options.Destination != "" {
		cmd.Env = append(os.Environ(), "SSH_ASKPASS_REQUIRE=never")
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
	if options.Destination != "" && !options.SFTP && options.RuleID == "" {
		input, wait, ptyErr := openPTYWithEnv(ctx, cmd.Path, cmd.Args[1:], cmd.Environ(), cmd.Dir, output)
		if ptyErr == nil {
			return input, func() error { defer cleanup(); return wait() }, nil
		}
		if !errors.Is(ptyErr, errPTYUnavailable) {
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
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return sessionInfo{}, err
	}
	id := hex.EncodeToString(key[:])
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
	s.info.Interactive = options.Protocol == "telnet" || options.Protocol == "serial" || (options.Destination != "" && !options.SFTP && options.RuleID == "")
	if options.Destination != "" && options.Protocol != "telnet" && options.Protocol != "serial" && !options.SFTP {
		s.sshProbe = append(append([]string{"-G"}, options.sshArgs...), "--", options.Destination)
	}
	if s.sshProbe != nil && s.info.Interactive {
		s.login = &sshLogin{}
		s.firstOutput = make(chan struct{})
	}
	var wait func() error
	var err error
	switch options.Protocol {
	case "telnet":
		address := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(int(options.Port)))
		password, _ := getCredential(options.credentials[0])
		s.input, wait, err = openTelnetWithOptions(ctx, address, s, telnetOptions{TerminalType: options.termType, Rows: 24, Cols: 80, Password: password})
	case "serial":
		s.input, wait, err = openSerialWithConfig(ctx, options.serial, s)
	default:
		var program string
		var args []string
		program, args, err = options.command()
		if err == nil {
			if s.local {
				dir, _ := os.UserHomeDir()
				s.input, wait, err = openPTYWithEnv(ctx, program, args, append(os.Environ(), "TERM="+options.termType), dir, s)
				s.info.Interactive = err == nil
			}
			if !s.local || errors.Is(err, errPTYUnavailable) {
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
	started := time.Now().Format(time.RFC3339)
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
		s.interrupted = ctx.Err() == nil && connectionInterrupted(options, err, s.output)
		for conn := range s.subscribers {
			conn.finish()
		}
		s.subscribers = nil
		s.mu.Unlock()
		cancel()
		if w.store != nil {
			if err := w.store.AddLog(LogEntry{ID: id, Title: title, Target: options.Destination, Started: started, Ended: time.Now().Format(time.RFC3339), Result: result}); err != nil {
				log.Print(err)
			}
		}
	}()
	if options.startup != "" {
		go func() {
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
var sshTransportFailure = regexp.MustCompile(`(?im)^(?:(?:ssh: |kex_exchange_identification: |banner exchange: |client_loop: |read from remote host ).*(?:connection reset(?: by peer)?|connection refused|connection timed out|broken pipe|no route to host|network is unreachable|operation timed out|temporary failure in name resolution)|connection (?:to .* )?closed by remote host|connection (?:closed|reset) by \S+ port [0-9]+|timeout, server .* not responding)\.?\r?$`)
var sshRejected = regexp.MustCompile(`(?im)^(?:host key verification failed|(?:\S+: )?permission denied \([^\r\n]+\))\.?\r?$`)

func connectionInterrupted(options sessionOptions, err error, output []byte) bool {
	switch options.Protocol {
	case "telnet":
		return err != nil
	case "serial":
		// A serial device ending its stream without cancellation is a hangup.
		return true
	}
	if options.Destination == "" || options.SFTP || err == nil {
		return false
	}
	var status interface{ ExitCode() int }
	if !errors.As(err, &status) || status.ExitCode() != 255 {
		return false
	}
	output = output[max(0, len(output)-loginLimit):]
	output = escapes.ReplaceAll(cursorMoves.ReplaceAll(output, []byte("\n")), nil)
	return !sshRejected.Match(output) && sshTransportFailure.Match(output)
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

func main() {
	if runAskpass() {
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
	store, err := openWorkspaceStore()
	if err != nil {
		reportStartupError("KyroTerm could not open its saved data", err)
		log.Fatal(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	if err := runNative(w, func() { stop(); w.waitSessions(5 * time.Second) }); err != nil {
		showFatalError("KyroTerm could not start", err.Error())
		log.Fatal(err)
	}
}

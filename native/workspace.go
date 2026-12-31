package native

import (
	"bytes"
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"kaliumterm/internal/sshtransport"
	"kaliumterm/internal/sshtransport/openssh"
	"kaliumterm/internal/vt5250"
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

	"github.com/egoist/mygo"
	kalium3270 "github.com/kaliumsoft/Kalium3270"
	"github.com/kaliumsoft/Kalium3270/vt"
	kalium5250 "github.com/kaliumsoft/Kalium5250"
	"golang.org/x/text/encoding/charmap"

	"kaliumterm/console"
	"kaliumterm/credential"
	"kaliumterm/i18n"
	"kaliumterm/pty"
	"kaliumterm/serial"
	"kaliumterm/storage"
)

const outputLimit = 1024 * 1024

type session struct {
	challenges  chan *challenge
	reuseKey    [32]byte
	states      chan string
	failure     error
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
	// peers take what is typed in this session's terminal; nil unless checked.
	peers atomic.Pointer[[]*keyTarget]
	// ready is closed once a forwarding session forwards; nil for others.
	ready chan struct{}
}

type mainframeTerminal struct {
	*vt.Terminal
	host  *kalium3270.Session // under the terminal, for file transfers
	busy  atomic.Bool         // the host files screen is typing: other input is dropped
	files *hostFiles          // its window, or nil; main thread
}

type sessionInfo struct {
	ID               string `json:"id"`
	Title            string `json:"title"`
	Latin1           bool   `json:"latin1"`
	SkipCloseConfirm bool   `json:"skip_close_confirm"`
	Interactive      bool   `json:"interactive"`
}

type sessionOptions struct {
	nativeSSH        *sshtransport.Options
	presentedKey     string // public key received in a built-in handshake
	Destination      string `json:"destination"`
	Protocol         string `json:"protocol"`
	Address          string `json:"address"`
	Port             uint16 `json:"port"`
	StartTLS         bool   `json:"start_tls,omitempty"`
	Baud             int    `json:"baud"`
	HostID           string `json:"host_id"`
	RuleID           string `json:"rule_id"`
	ForwardID        string `json:"forward_id,omitempty"`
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
	mainframe        storage.Host // a saved TN3270 or TN5250 host's options
	SSHPort, FTPPort uint16       // a Quick connect TN5250 host's file ports
	keepAlive        time.Duration
	// The user of a saved TN5250 host and the ID of the saved password.
	signOnUser, signOnSecret string
	keyPath                  string
	telnetUser               string
	userPrompts              string // extra Telnet prompts, as in the settings
	passwordPrompts          string
	jumps                    []sessionOptions  // the jump hosts, the first one connected to directly
	askpass                  []string          // environment that has ssh ask this process for passwords
	typed                    map[string]string // passwords typed before, by askpassRequest.key
	saveKeyTo                string            // a file to save the server's key in instead of checking it
}

// logins are the connection and its jump hosts, each a server to log in to.
func (options sessionOptions) logins() []sessionOptions {
	return append([]sessionOptions{options}, options.jumps...)
}

func (options sessionOptions) hasCredentials() bool {
	return slices.ContainsFunc(options.logins(), func(o sessionOptions) bool { return o.credentials != [3]string{} })
}

func (options sessionOptions) loginArgs() []string {
	return openssh.LoginArgs(options.RuleID != "", options.hasCredentials())
}

// mainframeConfig is the TN3270 connection to address. Dial checks the values.
func (options sessionOptions) mainframeConfig(address string) (kalium3270.Config, error) {
	host := options.mainframe
	cfg := kalium3270.Config{Address: address, StartTLS: options.StartTLS, TerminalType: host.TN3270TermType,
		Typeahead: host.Typeahead, NullSpace: host.NullSpace, DisableTN3270E: host.DisableTN3270E}
	var err error
	if cfg.TLS, err = hostTLS(host, options.StartTLS || options.Port == storage.Default3270Port); err != nil {
		return cfg, err
	}
	if host.Model != "" {
		if cfg.Model, err = strconv.Atoi(host.Model); err != nil {
			return cfg, fmt.Errorf(i18n.T("unknown 3270 model %q"), host.Model)
		}
	}
	switch host.CodePage {
	case "", "037":
	case "1047":
		cfg.CodePage = charmap.CodePage1047
	case "1140":
		cfg.CodePage = charmap.CodePage1140
	default:
		if cfg.CCSID, err = strconv.Atoi(host.CodePage); err != nil {
			return cfg, fmt.Errorf(i18n.T("unknown 3270 code page %q"), host.CodePage)
		}
	}
	if host.LUNames != "" {
		for _, name := range strings.Split(host.LUNames, ",") {
			cfg.LUNames = append(cfg.LUNames, strings.TrimSpace(name))
		}
	}
	if host.PrinterFile != "" {
		cfg.Printer = &kalium3270.PrinterConfig{Associate: host.PrinterAssociate}
	}
	return cfg, nil
}

// hostTLS is the TLS configuration of a TN3270 or TN5250 host, nil unless use.
func hostTLS(host storage.Host, use bool) (*tls.Config, error) {
	var config *tls.Config
	if use {
		config = &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: host.TLSInsecure} // chosen for this host
	}
	switch host.TLSMin {
	case "", "1.2":
	case "1.1", "1.0":
		if config != nil {
			config.MinVersion, config.CipherSuites = tls.VersionTLS11, oldHostCiphers()
			if host.TLSMin == "1.0" {
				config.MinVersion = tls.VersionTLS10
			}
		}
	default:
		return nil, fmt.Errorf(i18n.T("unknown TLS version %q"), host.TLSMin)
	}
	return config, nil
}

// midrangeConfig is the TN5250 connection to address. Dial checks the values.
func (options sessionOptions) midrangeConfig(address string) (kalium5250.Config, error) {
	host := options.mainframe
	// A 3270 host turned into a 5250 one may still list several LU names.
	device, _, _ := strings.Cut(host.LUNames, ",")
	cfg := kalium5250.Config{Address: address, DeviceName: strings.TrimSpace(device), StartTLS: options.StartTLS, Enhanced: host.Enhanced,
		KeepAlive: options.keepAlive}
	var err error
	if cfg.TLS, err = hostTLS(host, options.StartTLS || options.Port == storage.Default5250Port); err != nil {
		return cfg, err
	}
	switch host.Model {
	case "", "0":
	case "1":
		cfg.Model = 1
	default:
		return cfg, fmt.Errorf(i18n.T("unknown 5250 model %q"), host.Model)
	}
	if host.CodePage != "" {
		if cfg.CCSID, err = strconv.Atoi(host.CodePage); err != nil {
			return cfg, fmt.Errorf(i18n.T("unknown 5250 code page %q"), host.CodePage)
		}
	}
	if host.PrinterFile != "" {
		cfg.Printer = &kalium5250.PrinterConfig{Transform: host.PrinterTransform, Font: host.PrinterFont}
	} else if slices.Contains(midrangeDBCS, host.CodePage) && cfg.Model != 0 {
		return cfg, fmt.Errorf(i18n.T("code page %s is double-byte, which needs model 0 (24×80): change the host's model"), host.CodePage)
	}
	if host.AutoSignOn && cfg.Printer == nil {
		cfg.SignOn, err = options.signOn()
	}
	return cfg, err
}

// signOn reads the saved password of an automatic sign-on. Errors never quote it.
func (options sessionOptions) signOn() (*kalium5250.SignOnConfig, error) {
	host := options.mainframe
	level := 2
	switch host.PasswordLevel {
	case "", passwordMixed:
	case passwordUpper:
		level = 0
	default: // never guess: a wrong level counts as a failed sign-on
		return nil, fmt.Errorf(i18n.T("unknown password level %q: change it in the host"), host.PasswordLevel)
	}
	var password string
	if options.signOnUser != "" {
		var err error
		if password, err = credentialGet(options.signOnSecret); err != nil {
			return nil, fmt.Errorf(i18n.T("automatic sign-on: read the saved password: %w"), err)
		}
	}
	if password == "" {
		return nil, errors.New(i18n.T("automatic sign-on needs a user name and a saved password"))
	}
	return &kalium5250.SignOnConfig{User: options.signOnUser, Password: password, PasswordLevel: level,
		Program: host.SignOnProgram, Menu: host.SignOnMenu, Library: host.SignOnLibrary}, nil
}

var credentialGet = credential.Get

// errSignOn marks a failed automatic sign-on, which is never tried again by
// itself: the host disables a user after a few bad passwords.
var errSignOn = i18n.Error("automatic sign-on failed (not retried)")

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
			return "", nil, errors.New(i18n.T("enter an SSH host, config alias, or user@host"))
		}
		return "ssh", openssh.Args(options.Destination, options.sshArgs, options.RuleID != "", options.hasCredentials()), nil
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
	if s.ready != nil && s.sshProbe != nil && !s.forwarding() && forwardReadyLine.Match(s.output) {
		close(s.ready)
	}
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
	credentialVersion atomic.Uint64
	ctx               context.Context
	mu                sync.Mutex
	sessions          map[string]*session
	store             *storage.Store
	pending           int
	starting          map[string]bool   // forwarding rules being started
	ended             map[string]string // why a rule's forward last ended by itself; "" without an error
	tn5250            tn5250Cache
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

func (o sessionOptions) systemSSH(program string, args []string) openssh.Backend {
	return openssh.Backend{Command: func(ctx context.Context, subsystem bool) (*exec.Cmd, func(), error) {
		if subsystem {
			return processCommand(ctx, "ssh", openssh.SFTPArgs(o.Destination, o.sshArgs), o)
		}
		return processCommand(ctx, program, args, o)
	}}
}
func (w *workspace) create(openCtx context.Context, options, request sessionOptions, replacing bool) (_ sessionInfo, failed error) {
	if options.RuleID != "" {
		if err := w.claimForward(options.RuleID); err != nil {
			return sessionInfo{}, err
		}
		defer func() { w.releaseForward(options.RuleID, failed) }()
	}
	w.mu.Lock()
	limit := 24
	if replacing {
		limit++
	}
	if len(w.sessions)+w.pending >= limit {
		w.mu.Unlock()
		return sessionInfo{}, errors.New(i18n.T("session limit reached"))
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
		title = "Local shell" // stored in the session log
	}
	s := &session{info: sessionInfo{ID: id, Title: title, Latin1: options.latin1, SkipCloseConfirm: options.skipCloseConfirm}, cancel: cancel, local: options.Protocol == "" && options.Destination == "", reconnect: request, done: make(chan struct{})}
	s.info.Interactive = options.Protocol == "telnet" || ((options.Protocol == "3270" || options.Protocol == "5250") && options.mainframe.PrinterFile == "") || options.Protocol == "serial" || (options.Destination != "" && options.RuleID == "")
	if options.RuleID != "" {
		s.ready = make(chan struct{})
	}
	if options.nativeSSH != nil {
		s.prepared = options
		s.states = make(chan string, 8)
		s.challenges = make(chan *challenge)
	} else if options.Destination != "" && options.Protocol != "telnet" && options.Protocol != "3270" && options.Protocol != "5250" && options.Protocol != "serial" {
		s.sshProbe, s.prepared = options.probe(), options
	}
	if (s.sshProbe != nil && s.info.Interactive) || options.nativeSSH != nil {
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
	if options.nativeSSH != nil {
		p := &pendingTerminal{cancel: cancel}
		s.input = p
		wait = func() error { return w.runBuiltin(ctx, s, p, options) }
	} else {
		switch options.Protocol {
		case "telnet":
			address := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(int(options.Port)))
			password, _ := credential.Get(options.credentials[0])
			s.input, wait, err = openTelnetWithOptions(ctx, address, s, telnetOptions{TerminalType: options.termType, Rows: 24, Cols: 80,
				Username: options.telnetUser, Password: password, UserPrompts: options.userPrompts, PasswordPrompts: options.passwordPrompts})
		case "serial":
			s.input, wait, err = serial.Open(ctx, options.serial, s)
		case "3270":
			address := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(int(options.Port)))
			var mainframe *kalium3270.Session
			var cfg kalium3270.Config
			if cfg, err = options.mainframeConfig(address); err == nil {
				if cfg.Printer != nil {
					s.input = printerInput{}
					wait, err = openPrinter(ctx, cfg, options.mainframe.PrinterFile, s)
					break
				}
				mainframe, err = dialMainframe(ctx, cfg)
			}
			if err == nil {
				terminal := vt.New(mainframe, 24, 80)
				s.input = &mainframeTerminal{Terminal: terminal, host: mainframe}
				context.AfterFunc(ctx, func() { _ = terminal.Close() })
				wait = func() error {
					if _, err := io.Copy(s, terminal); err != nil {
						return err
					}
					return terminal.Wait()
				}
			}
		case "5250":
			address := net.JoinHostPort(strings.Trim(options.Address, "[]"), strconv.Itoa(int(options.Port)))
			var cfg kalium5250.Config
			var midrange *kalium5250.Session
			if cfg, err = options.midrangeConfig(address); err == nil {
				if cfg.Printer != nil {
					s.input = printerInput{}
					wait, err = openMidrangePrinter(ctx, cfg, options.mainframe.PrinterFile, s)
					break
				}
				if midrange, err = dialMidrange(ctx, cfg); err != nil && cfg.SignOn != nil {
					err = fmt.Errorf("%w: %w", errSignOn, err)
				}
			}
			if err == nil {
				terminal := vt5250.New(midrange, 24, 80)
				terminal.DBCS = slices.Contains(midrangeDBCS, options.mainframe.CodePage)
				terminal.CCSID = cfg.CCSID
				terminal.Library = w
				s.input = terminal
				if options.mainframe.Macro != "" {
					terminal.PlayOnConnect(options.mainframe.Macro)
				}
				context.AfterFunc(ctx, func() { _ = terminal.Close() })
				wait = func() error {
					if _, err := io.Copy(s, terminal); err != nil {
						return err
					}
					return terminal.Wait()
				}
			}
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
					backend := options.systemSSH(program, args)
					open := backend.Terminal
					if s.local || options.RuleID != "" {
						open = backend.Forward
					}
					var terminal sshtransport.Terminal
					terminal, err = open(ctx, sshtransport.Options{}, s)
					if err == nil {
						s.input, wait = terminal, terminal.Wait
					}
				}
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
		if options.RuleID != "" && ctx.Err() == nil {
			s.mu.Lock()
			reason := forwardFailure(options, err, s.output)
			s.mu.Unlock()
			w.setForwardEnded(options.RuleID, reason)
		}
		result := i18n.K("Closed")
		if err != nil && ctx.Err() == nil {
			result = err.Error()
			fmt.Fprintln(s, i18n.T("\nConnection ended:"), result)
		}
		s.mu.Lock()
		s.failure = err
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
	if options.nativeSSH == nil && options.startup != "" {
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

// oldHostCiphers adds to Go's suites the RSA key exchange and 3DES ones that
// old mainframes are limited to, which Go leaves out unless named. Not RC4.
func oldHostCiphers() []uint16 {
	var ids []uint16
	for _, suite := range append(tls.CipherSuites(), tls.InsecureCipherSuites()...) {
		if !strings.Contains(suite.Name, "RC4") {
			ids = append(ids, suite.ID)
		}
	}
	return ids
}

// mainframeTimeout bounds a TN3270 connection: a host that never offers
// STARTTLS, or never finishes negotiating, would otherwise be waited on forever.
var mainframeTimeout = 20 * time.Second

func dialMainframe(ctx context.Context, cfg kalium3270.Config) (*kalium3270.Session, error) {
	timed, cancel := context.WithTimeout(ctx, mainframeTimeout)
	defer cancel()
	mainframe, err := kalium3270.Dial(timed, cfg)
	if err != nil && ctx.Err() == nil && errors.Is(timed.Err(), context.DeadlineExceeded) {
		if cfg.StartTLS {
			return nil, fmt.Errorf(i18n.T("no STARTTLS from %s after %s: clear Use STARTTLS if the host does not support it"), cfg.Address, mainframeTimeout)
		}
		return nil, fmt.Errorf(i18n.T("no TN3270 answer from %s after %s"), cfg.Address, mainframeTimeout)
	}
	return mainframe, err
}

// dialMidrange is dialMainframe for TN5250.
func dialMidrange(ctx context.Context, cfg kalium5250.Config) (*kalium5250.Session, error) {
	timed, cancel := context.WithTimeout(ctx, mainframeTimeout)
	defer cancel()
	midrange, err := kalium5250.Dial(timed, cfg)
	if err != nil && ctx.Err() == nil && errors.Is(timed.Err(), context.DeadlineExceeded) {
		if cfg.StartTLS {
			return nil, fmt.Errorf(i18n.T("no STARTTLS from %s after %s: clear Use STARTTLS if the host does not support it"), cfg.Address, mainframeTimeout)
		}
		return nil, fmt.Errorf(i18n.T("no TN5250 answer from %s after %s"), cfg.Address, mainframeTimeout)
	}
	return midrange, err
}

// connectionInterrupted reports whether to connect again. sentSaved is set
// when a saved secret answered ssh: closed early after that, it was likely
// refused, and must not be sent again and again.
func connectionInterrupted(options sessionOptions, err error, output []byte, sentSaved bool) bool {
	if options.nativeSSH != nil {
		return sshtransport.Retryable(err)
	}
	switch options.Protocol {
	case "telnet":
		return err != nil
	case "5250":
		// Reconnecting would send the saved password again.
		if options.mainframe.AutoSignOn && options.mainframe.PrinterFile == "" {
			return false
		}
		// As 3270: a printer's output errors would repeat.
		return err != nil && !errors.Is(err, kalium5250.ErrPrinterOutput)
	case "3270":
		// A printer that cannot write its file would fail the same way again.
		return err != nil && !errors.Is(err, kalium3270.ErrPrinterOutput)
	case "serial":
		// A serial device ending its stream without cancellation is a hangup.
		return true
	}
	if options.Destination == "" || err == nil {
		return false
	}
	output = output[max(0, len(output)-loginLimit):]
	output = escapes.ReplaceAll(cursorMoves.ReplaceAll(output, []byte("\n")), nil)
	_, connected := loginState(output)
	return openssh.Interrupted(err, output, sentSaved, connected)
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
// kaliumterm.log in dir: the window's process has no terminal to show them.
func keepLog(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	path := filepath.Join(dir, "kaliumterm.log")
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

// adoptLegacyEnv renames KYROTERM_ variables, from the app's former name, to
// KALIUMTERM_ ones. After an update on disk, a still running KyroTerm starts
// this binary as its askpass or jump helper with them, and users may have set
// KYROTERM_DATA.
func adoptLegacyEnv() {
	for _, entry := range os.Environ() {
		name, value, _ := strings.Cut(entry, "=")
		suffix, ok := strings.CutPrefix(name, "KYROTERM_")
		if !ok {
			continue
		}
		if _, set := os.LookupEnv("KALIUMTERM_" + suffix); !set {
			_ = os.Setenv("KALIUMTERM_"+suffix, value)
		}
		_ = os.Unsetenv(name)
	}
}

// loadLanguage loads the interface's language, with the user's own files
// in dir/lang.
func loadLanguage(dir, choice string) {
	i18n.Load(filepath.Join(dir, "lang"), choice, mygo.App.PreferredLanguages())
	if code := i18n.Current(); code == "es" || strings.HasPrefix(code, "es-") { // MyGo's own menus, as Copy and Paste
		mygo.App.SetLanguages(code)
	}
}

// Run starts KaliumTerm or handles a helper invocation.
func Run(version string, icon []byte, license string) {
	appVersion, appIcon, licenseText = version, icon, license
	adoptLegacyEnv()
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
	store, err := storage.OpenStore(os.Getenv("KALIUMTERM_DATA"))
	if err != nil {
		reportStartupError(i18n.T("KaliumTerm could not open its saved data"), err)
		log.Fatal(err)
	}
	if err := keepLog(store.Dir()); err != nil {
		log.Print(err)
	}
	credential.PlainDir = store.Dir()
	loadLanguage(store.Dir(), store.Snapshot().Settings.Language)
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	if err := runNative(w, func() { stop(); w.waitSessions(5 * time.Second) }); err != nil {
		console.ShowFatalError(i18n.T("KaliumTerm could not start"), err.Error())
		log.Fatal(err)
	}
}

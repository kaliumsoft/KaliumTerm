package native

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"maps"
	"net"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

// sshLogin is what a terminal session shows of its ssh logging in. The
// session's lock guards it.
type sshLogin struct {
	done    bool // the user typed something else than an answer: login is over
	typed   []byte
	secrets map[string]string // passwords typed, by ssh's prompt; only in memory
	asking  string            // the key of the prompt KyroTerm itself shows for ssh; "" without one
	answer  chan<- *string    // takes what is typed at it, or nil for Ctrl+C
}

// secretTries are the secrets given to ssh, by prompt.
type secretTries map[string][]string

// next is the first of the known secrets not given to this prompt yet.
func (t secretTries) next(prompt string, known []string) (string, bool) {
	for _, secret := range known {
		if secret != "" && !slices.Contains(t[prompt], secret) {
			t[prompt] = append(t[prompt], secret)
			return secret, true
		}
	}
	return "", false
}

// answerLogin answers what the ssh of a session asks: with the saved
// secrets, each once, and then with what the user types in the terminal.
func (s *session) answerLogin(ctx context.Context, options sessionOptions) func(askpassRequest) (string, bool) {
	tries := secretTries{}
	var mu sync.Mutex
	return func(ask askpassRequest) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		if secret, ok := tries.next(ask.key(), options.savedSecrets(ask)); ok {
			s.sentSaved.Store(true)
			return secret, true
		}
		if s.login == nil {
			return "", false
		}
		return s.askInTerminal(ctx, ask)
	}
}

// askInTerminal shows ssh's prompt in the session's terminal, as ssh does
// when it asks itself, and returns the line typed there, which is not shown.
func (s *session) askInTerminal(ctx context.Context, ask askpassRequest) (string, bool) {
	answer := make(chan *string, 1)
	s.mu.Lock()
	l := s.login
	l.asking, l.answer, l.typed, l.done = ask.key(), answer, nil, false
	text := strings.ReplaceAll(ask.Prompt, "\n", "\r\n") + " "
	if n := len(s.output); n > 0 && s.output[n-1] != '\n' {
		text = "\r\n" + text
	}
	s.mu.Unlock()
	_, _ = io.WriteString(s, text)
	select {
	case secret := <-answer:
		_, _ = io.WriteString(s, "\r\n")
		if secret == nil {
			return "", false
		}
		return *secret, true
	case <-ctx.Done():
		return "", false
	}
}

// waitLogin waits until an SSH session is connected, and reports whether it
// is. What is typed earlier is lost when ssh asks for a password itself.
//
// shortcut: a server's banner looks like a shell, so without askpass the
// output must also rest for a second; a password prompt that comes later than
// that still loses it. Use ssh's LocalCommand if that matters.
func (s *session) waitLogin(askpass bool) bool {
	const rest, limit = time.Second, 5 * time.Second
	var size int64
	var changed, connected time.Time
	for {
		select {
		case <-s.done:
			return false
		case <-time.After(50 * time.Millisecond):
		}
		if _, ok := s.loggedIn(); !ok {
			connected = time.Time{}
			continue
		}
		s.mu.Lock()
		now, total := time.Now(), s.offset+int64(len(s.output))
		s.mu.Unlock()
		if connected.IsZero() {
			connected, changed = now, now
		}
		if total != size {
			size, changed = total, now
		}
		if askpass || now.Sub(changed) >= rest || now.Sub(connected) >= limit {
			return true
		}
	}
}

// loginLimit is how much of a session's first output its login can be in.
const loginLimit = 16 << 10

var (
	cursorMoves = regexp.MustCompile(`\x1b\[[0-9;]*[Hf]`)
	escapes     = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[()][0-9A-Z]|[=>78])`)
	loginPrompt = regexp.MustCompile(`(?i)^(?:\S+@\S+'s password:|Enter passphrase for key '.*':|Enter PIN for .+:|\(\S+@\S+\) .+)$`)
	// sshNotice is what ssh itself writes before a login is complete.
	sshNotice = regexp.MustCompile(`^(?:\*\* |Permission denied|Authenticated with|Warning: |ssh: |Connection |Received disconnect|Disconnected)`)
)

// loginState reads a session's first output: the prompt ssh waits at, if
// any, and whether the remote side has shown something since the last one.
//
// shortcut: a server's banner before a login without any prompt counts as
// connected, use ssh's LocalCommand if opening SFTP that early matters.
func loginState(output []byte) (prompt string, connected bool) {
	// The Windows console moves the cursor instead of ending lines.
	text := escapes.ReplaceAll(cursorMoves.ReplaceAll(output, []byte("\n")), nil)
	for _, line := range bytes.Split(text, []byte("\n")) {
		prompt = ""
		switch line := string(bytes.TrimSpace(line)); {
		case loginPrompt.MatchString(line):
			prompt, connected = line, false
		case line != "" && !sshNotice.MatchString(line):
			connected = true
		}
	}
	return prompt, connected
}

// reusable tells a password from a one-time code.
func reusable(prompt string) bool {
	prompt = strings.ToLower(prompt)
	return strings.Contains(prompt, "password") || strings.Contains(prompt, "passphrase")
}

// noteInput remembers a password typed at ssh's own prompt, for SFTP to log
// in with. It looks no further once the login is over. It reports whether
// data answers a prompt of KyroTerm's own, and so is not for ssh.
func (s *session) noteInput(data []byte) (answered bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.login
	if l == nil {
		return false
	}
	prompt := l.asking
	if prompt == "" {
		if l.done {
			return false
		}
		if s.offset > 0 || len(s.output) > loginLimit {
			l.done, l.typed = true, nil
			return false
		}
		var connected bool
		if prompt, connected = loginState(s.output); prompt == "" {
			l.done, l.typed = connected, nil
			return false
		}
	}
	reply := func(secret *string) {
		if l.answer != nil {
			l.answer <- secret
			l.asking, l.answer = "", nil
		}
	}
	answered = l.asking != ""
	// Arrow keys and the marks of a bracketed paste are not part of a password.
	for _, b := range escapes.ReplaceAll(data, nil) {
		switch {
		case b == '\r' || b == '\n':
			if len(l.typed) > 0 && reusable(prompt) {
				if l.secrets == nil {
					l.secrets = map[string]string{}
				}
				l.secrets[prompt] = string(l.typed)
			}
			line := string(l.typed)
			l.typed = nil
			reply(&line)
			return answered
		case b == 0x03 && answered: // the terminal ends ssh on Ctrl+C
			l.typed = nil
			reply(nil)
			return false
		case b == 0x7f || b == '\b':
			_, size := utf8.DecodeLastRune(l.typed)
			l.typed = l.typed[:len(l.typed)-size]
		case b < ' ':
			l.typed = nil
		default:
			l.typed = append(l.typed, b)
		}
	}
	return answered
}

// loggedIn reports whether an SSH session is connected, and the passwords
// typed to get there.
func (s *session) loggedIn() (map[string]string, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.login == nil || s.closed {
		return nil, false
	}
	connected := s.login.done || s.offset > 0 || len(s.output) > loginLimit
	if !connected {
		_, connected = loginState(s.output)
	}
	if !connected {
		return nil, false
	}
	return maps.Clone(s.login.secrets), true
}

type askpassRequest struct{ Token, Prompt, Hop string }

// key names the prompt among those of all servers of a connection. For the
// destination it is the prompt itself.
func (r askpassRequest) key() string {
	if r.Hop == "" {
		return r.Prompt
	}
	return "jump " + r.Hop + ": " + r.Prompt
}

type askpassReply struct {
	Secret string
	OK     bool
}

// serveAskpass answers the prompts of one ssh, until ctx ends. ssh starts
// this program to ask, which connects back with the token in its environment.
func serveAskpass(ctx context.Context, answer func(askpassRequest) (string, bool)) (env []string, err error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(key[:])
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				var request askpassRequest
				if json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&request) != nil ||
					subtle.ConstantTimeCompare([]byte(request.Token), []byte(token)) != 1 {
					return
				}
				request.Prompt = strings.TrimSpace(request.Prompt)
				secret, ok := answer(request)
				_ = json.NewEncoder(conn).Encode(askpassReply{secret, ok})
			}()
		}
	}()
	return []string{"SSH_ASKPASS=" + executable, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=kyroterm-local",
		"KYROTERM_ASKPASS_ADDRESS=" + listener.Addr().String(), "KYROTERM_ASKPASS_TOKEN=" + token}, nil
}

// askApp asks the KyroTerm at address for the answer to ssh's prompt.
func askApp(address, prompt string) (string, bool) {
	conn, err := net.DialTimeout("tcp", address, 10*time.Second)
	if err != nil {
		return "", false
	}
	defer conn.Close()
	var reply askpassReply
	if json.NewEncoder(conn).Encode(askpassRequest{os.Getenv("KYROTERM_ASKPASS_TOKEN"), prompt, os.Getenv(hopEnv)}) != nil ||
		json.NewDecoder(conn).Decode(&reply) != nil {
		return "", false
	}
	return reply.Secret, reply.OK
}

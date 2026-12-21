package main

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
	"strings"
	"time"
	"unicode/utf8"
)

// sshLogin is what a terminal session shows of its ssh logging in. The
// session's lock guards it.
type sshLogin struct {
	done    bool // the user typed something else than an answer: login is over
	typed   []byte
	secrets map[string]string // passwords typed, by ssh's prompt; only in memory
}

// loginLimit is how much of a session's first output its login can be in.
const loginLimit = 16 << 10

var (
	cursorMoves = regexp.MustCompile(`\x1b\[[0-9;]*[Hf]`)
	escapes     = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[()][0-9A-Z]|[=>78])`)
	loginPrompt = regexp.MustCompile(`(?i)^(?:\S+@\S+'s password:|Enter passphrase for key '.*':|\(\S+@\S+\) .+)$`)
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
// in with. It looks no further once the login is over.
func (s *session) noteInput(data []byte) {
	s.mu.Lock()
	defer s.mu.Unlock()
	l := s.login
	if l == nil || l.done {
		return
	}
	if s.offset > 0 || len(s.output) > loginLimit {
		l.done, l.typed = true, nil
		return
	}
	prompt, connected := loginState(s.output)
	if prompt == "" {
		l.done, l.typed = connected, nil
		return
	}
	for _, b := range data {
		switch {
		case b == '\r' || b == '\n':
			if len(l.typed) > 0 && reusable(prompt) {
				if l.secrets == nil {
					l.secrets = map[string]string{}
				}
				l.secrets[prompt] = string(l.typed)
			}
			l.typed = nil
			return
		case b == 0x7f || b == '\b':
			_, size := utf8.DecodeLastRune(l.typed)
			l.typed = l.typed[:len(l.typed)-size]
		case b < ' ':
			l.typed = nil
		default:
			l.typed = append(l.typed, b)
		}
	}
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

type askpassRequest struct{ Token, Prompt string }

type askpassReply struct {
	Secret string
	OK     bool
}

// serveAskpass answers the prompts of one ssh, until ctx ends. ssh starts
// this program to ask, which connects back with the token in its environment.
func serveAskpass(ctx context.Context, answer func(prompt string) (string, bool)) (env []string, err error) {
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
				secret, ok := answer(strings.TrimSpace(request.Prompt))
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
	if json.NewEncoder(conn).Encode(askpassRequest{os.Getenv("KYROTERM_ASKPASS_TOKEN"), prompt}) != nil ||
		json.NewDecoder(conn).Decode(&reply) != nil {
		return "", false
	}
	return reply.Secret, reply.OK
}

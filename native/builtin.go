package native

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"sync"

	"golang.org/x/crypto/ssh"

	"kaliumterm/credential"
	"kaliumterm/i18n"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/internal/sshtransport/builtin"
)

type builtinPrompt func(context.Context, string, bool) (string, bool)

// builtinBackend serves one login: each saved secret is given once, then ask
// and challenge have the user answer. Either can be nil.
func (w *workspace) builtinBackend(ask, challenge builtinPrompt) builtin.Backend {
	tries := secretTries{} // what each hop was given, saved or typed
	hop := func(o tr.Options, key bool) string {
		return fmt.Sprintf("%t %s@%s:%d", key, o.User, o.Host, o.Port)
	}
	saved := func(o tr.Options, key bool) (string, bool) {
		ids := o.Credentials[:2]
		if key {
			ids = o.Credentials[2:]
		}
		var known []string
		for _, id := range ids {
			if id != "" {
				if value, err := credential.Get(id); err == nil {
					known = append(known, value)
				}
			}
		}
		return tries.next(hop(o, key), known)
	}
	rejected := errors.New("the saved password was rejected")
	return builtin.Backend{
		KnownKeys: func(o tr.Options) []string {
			files, _ := standardTrustFiles() // Verify reports the error
			var types []string
			for _, key := range knownPublicKeys(o, w.snapshot().KnownHosts, files) {
				types = append(types, key.Type())
			}
			return types
		},
		Verify: func(ctx context.Context, o tr.Options, remote net.Addr, key ssh.PublicKey) error {
			files, err := standardTrustFiles()
			if err != nil {
				return err
			}
			return verifyBuiltin(o, remote, key, w.snapshot().KnownHosts, files)
		},
		Secret: func(ctx context.Context, o tr.Options, key bool) (string, error) {
			if value, ok := saved(o, key); ok {
				return value, nil
			}
			prompt := o.User + "@" + o.Host + "'s password:"
			if key {
				prompt = "Enter passphrase for key '" + o.KeyPath + "':"
			}
			id := hop(o, key)
			again := len(tries[id]) > 0
			if ask != nil {
				if value, ok := ask(ctx, prompt, again); ok {
					tries[id] = append(tries[id], value)
					return value, nil
				}
			} else if again {
				return "", rejected
			}
			return "", context.Canceled
		},
		Challenge: func(ctx context.Context, o tr.Options, message, question string, echo bool) (string, error) {
			// ssh heads a server's question with the user and host, which
			// passwordPrompt expects; which ones does not matter here.
			password := !echo && passwordPrompt.MatchString("(u@h) "+strings.ToLower(strings.TrimSpace(question)))
			if password {
				if value, ok := saved(o, false); ok {
					return value, nil
				}
			}
			id := hop(o, false)
			if challenge != nil {
				value, ok := challenge(ctx, message, echo)
				if !ok {
					return "", context.Canceled
				}
				if password {
					tries[id] = append(tries[id], value)
				}
				return value, nil
			}
			if password && len(tries[id]) > 0 {
				return "", rejected
			}
			return "", errors.New(i18n.T("no credential available"))
		},
	}
}

// pendingTerminal retains the latest window size while the handshake runs.
// Input during authentication belongs exclusively to the local prompt.
type pendingTerminal struct {
	sync.Mutex
	terminal   tr.Terminal
	rows, cols uint16
	cancel     context.CancelFunc
}

func (p *pendingTerminal) Close() error { p.cancel(); return nil }
func (p *pendingTerminal) Write(data []byte) (int, error) {
	p.Lock()
	t := p.terminal
	p.Unlock()
	if t == nil {
		if strings.ContainsRune(string(data), 3) {
			p.cancel()
		}
		return len(data), nil
	}
	return t.Write(data)
}
func (p *pendingTerminal) Resize(rows, cols uint16) error {
	p.Lock()
	defer p.Unlock()
	p.rows, p.cols = rows, cols
	if p.terminal != nil {
		return p.terminal.Resize(rows, cols)
	}
	return nil
}

func (w *workspace) runBuiltin(ctx context.Context, s *session, p *pendingTerminal, o sessionOptions) error {
	b := w.builtinBackend(func(ctx context.Context, prompt string, _ bool) (string, bool) {
		return s.askInTerminal(ctx, askpassRequest{Prompt: prompt})
	}, s.challenge)
	b.State = func(state string) {
		select {
		case s.states <- state:
		default:
		}
	}
	s.reuseKey = w.connectionKey(o)
	open := b.Terminal
	if o.nativeSSH.Rule != nil {
		open = b.Forward
	}
	t, err := open(ctx, *o.nativeSSH, s)
	if err != nil {
		return err
	}
	p.Lock()
	p.terminal = t
	if p.rows != 0 {
		err = t.Resize(p.rows, p.cols)
	}
	p.Unlock()
	if err != nil {
		t.Close()
		return tr.Failure(tr.Network, err)
	}
	s.mu.Lock()
	if s.ready != nil {
		close(s.ready) // Forward returns only once it listens
	}
	s.login.done = true
	select {
	case <-s.firstOutput:
	default:
		close(s.firstOutput)
	}
	s.mu.Unlock()
	if o.startup != "" {
		script := strings.ReplaceAll(strings.ReplaceAll(o.startup, "\r\n", "\n"), "\n", "\r")
		if _, err = io.WriteString(t, script+"\r"); err != nil {
			t.Close()
			return tr.Failure(tr.Network, err)
		}
	}
	return t.Wait()
}

func builtinOptions(o sessionOptions) (*tr.Options, error) {
	user, host, _ := cutUser(o.Destination)
	if user == "" || host == "" || !validForwardHost(host) {
		return nil, tr.Failure(tr.Unsupported, errors.New(i18n.T("built-in SSH needs a direct host and username")))
	}
	if !destinationPattern.MatchString(o.Destination) {
		return nil, errors.New(i18n.T("invalid SSH destination"))
	}
	result := &tr.Options{Host: host, User: user, Port: o.Port, KeyPath: o.keyPath, Credentials: o.credentials, Term: o.termType}
	for _, j := range o.jumps {
		if j.nativeSSH == nil {
			return nil, errors.New(i18n.T("select Built-in SSH for every jump host"))
		}
		result.Jumps = append(result.Jumps, *j.nativeSSH)
	}
	return result, nil
}

// Include trust files and key material as well as resolved profile references.
func (w *workspace) connectionKey(o sessionOptions) [32]byte {
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.Encode(o.nativeSSH)
	enc.Encode(w.credentialVersion.Load())
	enc.Encode(o.workspaceKeys)
	paths, err := standardTrustFiles()
	if err != nil {
		return [32]byte{}
	}
	if o.keyPath != "" {
		paths = append(paths, o.keyPath)
	}
	for _, hop := range o.nativeSSH.Jumps {
		if hop.KeyPath != "" {
			paths = append(paths, hop.KeyPath)
		}
	}
	for _, path := range paths {
		data, err := os.ReadFile(path)
		if err != nil && !os.IsNotExist(err) {
			return [32]byte{}
		}
		enc.Encode(path)
		enc.Encode(sha256.Sum256(data))
		clear(data)
	}
	return [32]byte(h.Sum(nil))
}

var errSeparate = i18n.Error("Cannot reuse the terminal connection")

func (w *workspace) sharedFiles(ctx context.Context, target fileTarget, o sessionOptions) (io.ReadWriteCloser, error) {
	s := w.lookup(target.SessionID)
	if s == nil || s.reconnect.HostID != target.Host || s.prepared.nativeSSH == nil {
		return nil, errSeparate
	}
	if _, ok := s.loggedIn(); !ok || s.reuseKey == [32]byte{} || s.reuseKey != w.connectionKey(o) {
		return nil, errSeparate
	}
	p := s.input.(*pendingTerminal)
	p.Lock()
	channel, ok := p.terminal.(interface {
		OpenFiles(context.Context) (io.ReadWriteCloser, error)
	})
	p.Unlock()
	if !ok {
		return nil, errSeparate
	}
	stream, err := channel.OpenFiles(ctx)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", errSeparate, err)
	}
	return stream, nil
}

package native

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/json"
	"errors"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"io"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/internal/sshtransport/builtin"
	"kaliumterm/storage"
	"net"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBuiltinAuthentication(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, password := range []string{"wrong", "right"} {
		server := startSSHServer(t, "127.0.0.1", "password")
		verified := false
		b := builtin.Backend{Verify: func(_ context.Context, _ tr.Options, _ net.Addr, k ssh.PublicKey) error {
			verified = string(ssh.MarshalAuthorizedKey(k)) == server.key+"\n"
			if !verified {
				return errors.New("wrong key")
			}
			return nil
		}, Secret: func(context.Context, tr.Options, bool) (string, error) {
			if !verified {
				t.Fatal("secret before verification")
			}
			return password, nil
		}}
		o := tr.Options{Host: server.host, Port: server.port, User: "al"}
		client, err := b.Dial(t.Context(), o)
		if client != nil {
			client.Close()
		}
		if (err == nil) != (password == "right") || tr.Retryable(err) {
			t.Fatal(err)
		}
		events, _ := server.log()
		// A wrong password is tried three times; "in al" can come late.
		if password == "wrong" && !slices.Equal(events, slices.Repeat([]string{"password al wrong"}, 3)) ||
			!slices.Equal(events[:min(1, len(events))], []string{"password al " + password}) ||
			password == "right" && len(events) > 2 {
			t.Fatal(events)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = b.Dial(ctx, o); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

func TestBuiltinJumpChain(t *testing.T) {
	first := startSSHServer(t, "127.0.0.1", "password")
	second := startSSHServer(t, "127.0.0.1", "password")
	target := startSSHServer(t, "127.0.0.1", "password")
	first.secret, second.secret, target.secret = "alpha", "bravo", "charlie"
	pins := []storage.KnownHost{first.known(), second.known(), target.known()}
	b := builtin.Backend{
		Verify: func(_ context.Context, o tr.Options, addr net.Addr, key ssh.PublicKey) error {
			return verifyBuiltin(o, addr, key, pins, nil)
		},
		Secret: func(_ context.Context, o tr.Options, _ bool) (string, error) {
			return map[string]string{"a": "alpha", "c": "bravo", "d": "charlie"}[o.Credentials[0]], nil
		},
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a, c, d := first.saved("a"), second.saved("c"), target.saved("d")
	c.JumpID, d.JumpID = &a.ID, &c.ID
	a.SSHEngine, d.SSHEngine = "builtin", "builtin"
	w := workspace{store: store}
	save := func() {
		if err := store.Update(func(data *storage.Data) error { data.Hosts = []storage.Host{a, c, d}; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	save()
	if w.prepareSession(&sessionOptions{HostID: d.ID}) == nil {
		t.Fatal("mixed engines accepted")
	}
	c.SSHEngine = "builtin"
	save()
	opts := sessionOptions{HostID: d.ID}
	if err := w.prepareSession(&opts); err != nil {
		t.Fatal(err)
	}
	o := *opts.nativeSSH
	t.Setenv("PATH", t.TempDir())
	original := pins[1].Key
	pins[1].Key = pins[0].Key
	var problem *hostKeyError
	if _, err = b.Dial(t.Context(), o); !errors.As(err, &problem) || !problem.problem.Changed {
		t.Fatal(err)
	}
	if events, _ := second.log(); len(events) != 0 {
		t.Fatal(events)
	}
	pins[1].Key = original
	for range 10 {
		client, err := b.Dial(t.Context(), o)
		if err != nil {
			t.Fatal(err)
		}
		if err = client.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for _, server := range []*testSSHServer{first, second, target} {
		eventually(t, "all jump connections to close", func() string { return server.host }, func() bool { server.mu.Lock(); defer server.mu.Unlock(); return len(server.conns) == 0 })
		if events, _ := server.log(); !slices.Contains(events, "password al "+server.secret) {
			t.Errorf("server on port %d did not authenticate: %v", server.port, events)
		}
	}
}

func TestBuiltinTerminal(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Update(func(d *storage.Data) error { d.KnownHosts = []storage.KnownHost{server.known()}; return nil }); err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), store: store, sessions: map[string]*session{}}
	tempHome(t)
	t.Setenv("PATH", t.TempDir())
	o := sessionOptions{Destination: "al@" + server.host, Port: server.port, startup: "echo ready"}
	o.nativeSSH, err = builtinOptions(o)
	if err != nil {
		t.Fatal(err)
	}
	info, err := w.create(t.Context(), o, o, false)
	if err != nil {
		t.Fatal(err)
	}
	s := w.lookup(info.ID)
	defer s.cancel()
	output := func() string { s.mu.Lock(); defer s.mu.Unlock(); return string(s.output) }
	eventually(t, "password", output, func() bool { return strings.Contains(output(), "password:") })
	if err = s.resize(42, 120); err != nil {
		t.Fatal(err)
	}
	if err = s.writeInput([]byte("right\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "snippet", output, func() bool { _, typed := server.log(); return typed == "echo ready\r" })
	if strings.Contains(output(), "right") {
		t.Fatal("password echoed")
	}
	server.drop()
	ended(t, s, output)
	if !s.interrupted {
		t.Fatal(output())
	}
}

func TestBuiltinSFTP(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	t.Setenv("PATH", t.TempDir())
	b := builtin.Backend{Verify: func(_ context.Context, o tr.Options, addr net.Addr, key ssh.PublicKey) error {
		return verifyBuiltin(o, addr, key, []storage.KnownHost{server.known()}, nil)
	}, Secret: func(context.Context, tr.Options, bool) (string, error) { return "right", nil }}
	wire, err := b.SFTP(t.Context(), tr.Options{Host: server.host, Port: server.port, User: "al"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	defer wire.Close()
	c, err := newSFTPClient(wire)
	if err != nil {
		t.Fatal(err)
	}
	for _, size := range []int{15, 70*sftpChunkSize + 5} {
		want := randomBytes(size)
		if err = c.Upload("/new", bytes.NewReader(want), 0); err != nil {
			t.Fatal(err)
		}
		var got bytes.Buffer
		if err = c.Download("/new", &got); err != nil || !bytes.Equal(got.Bytes(), want) {
			t.Fatalf("downloaded %d of %d: %v", got.Len(), size, err)
		}
	}
}

func TestEngineSelection(t *testing.T) {
	for _, engine := range []string{"", "openssh", "builtin", "other"} {
		var h storage.Host
		raw, err := json.Marshal(storage.Host{ID: "test", Protocol: storage.ProtocolSSH, SSHEngine: engine, Address: "host", Username: "al"})
		if err != nil {
			t.Fatal(err)
		}
		err = json.Unmarshal(raw, &h)
		if (err == nil) != (engine != "other") || err == nil && h.SSHEngine != engine {
			t.Fatalf("%s: %v", engine, err)
		}
	}
	w := &workspace{}
	o := sessionOptions{Destination: "al@host", Protocol: "ssh"}
	if err := w.prepareSession(&o); err != nil || o.nativeSSH != nil {
		t.Fatalf("Quick Connect: %v", err)
	}
}

func TestFilesOutliveTerminal(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	b := builtin.Backend{Verify: func(_ context.Context, o tr.Options, addr net.Addr, key ssh.PublicKey) error {
		return verifyBuiltin(o, addr, key, []storage.KnownHost{server.known()}, nil)
	}, Secret: func(context.Context, tr.Options, bool) (string, error) { return "right", nil }}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	term, err := b.Terminal(ctx, tr.Options{Host: server.host, Port: server.port, User: "al"}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	files, err := term.(interface {
		OpenFiles(context.Context) (io.ReadWriteCloser, error)
	}).OpenFiles(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	cancel()
	c, err := newSFTPClient(files)
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Upload("/file", strings.NewReader("alive"), 0); err != nil {
		t.Fatal(err)
	}
	if events, _ := server.log(); len(events) != 2 {
		t.Fatal(events)
	}
}

func TestBuiltinChallenge(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "keyboard-interactive")
	b := builtin.Backend{Verify: func(_ context.Context, o tr.Options, addr net.Addr, key ssh.PublicKey) error {
		return verifyBuiltin(o, addr, key, []storage.KnownHost{server.known()}, nil)
	}, Challenge: func(_ context.Context, _ tr.Options, _, question string, echo bool) (string, error) {
		if echo || question != "Password: " {
			return "", errors.New("unexpected question")
		}
		return "right", nil
	}}
	c, err := b.Dial(t.Context(), tr.Options{Host: server.host, Port: server.port, User: "al"})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

// startBuiltinSession opens a saved Built-in SSH host of server.
func startBuiltinSession(t *testing.T, server *testSSHServer, secret string) (*session, func() string) {
	t.Helper()
	host := server.saved("box")
	host.SSHEngine = "builtin"
	w := sshWorkspace(t, map[string]string{"box": secret},
		storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()}})
	return openTestSession(t, w, "box")
}

// answerDialog answers the next keyboard-interactive dialog of s.
func answerDialog(t *testing.T, s *session, output func() string, answer string) {
	t.Helper()
	select {
	case q := <-s.challenges:
		q.reply <- &answer
	case <-time.After(15 * time.Second):
		t.Fatalf("no dialog: %q", output())
	}
}

func shellWithoutDialog(t *testing.T, s *session, output func() string) {
	t.Helper()
	eventually(t, "the shell", output, func() bool {
		select {
		case q := <-s.challenges:
			t.Fatalf("dialog: %q", q.message)
		default:
		}
		return strings.Contains(output(), "shell$ ")
	})
}

func TestBuiltinSavedPassword(t *testing.T) {
	for _, method := range []string{"password", "keyboard-interactive"} {
		t.Run(method, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", method)
			s, output := startBuiltinSession(t, server, "right")
			shellWithoutDialog(t, s, output)
			events, _ := server.log()
			if want := []string{method + " al right", "in al"}; !slices.Equal(events, want) {
				t.Errorf("the server saw %q, want %q", events, want)
			}
		})
	}
}

// A stale saved password is sent once, and a mistyped one is asked for again.
func TestBuiltinStalePassword(t *testing.T) {
	for _, method := range []string{"password", "keyboard-interactive"} {
		t.Run(method, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", method)
			s, output := startBuiltinSession(t, server, "old")
			for i, answer := range []string{"wrong", "right"} {
				if method == "keyboard-interactive" {
					answerDialog(t, s, output, answer)
					continue
				}
				eventually(t, "the question", output, func() bool { return strings.Count(output(), "password: ") == i+1 })
				if err := s.writeInput([]byte(answer + "\r")); err != nil {
					t.Fatal(err)
				}
			}
			eventually(t, "the shell", output, func() bool { return strings.Contains(output(), "shell$ ") })
			events, _ := server.log()
			want := []string{method + " al old", method + " al wrong", method + " al right", "in al"}
			if !slices.Equal(events, want) {
				t.Errorf("the server saw %q, want %q", events, want)
			}
		})
	}
}

func TestBuiltinStalePasswordOnceForBothMethods(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password", "keyboard-interactive")
	s, output := startBuiltinSession(t, server, "old")
	for i := range 2 {
		eventually(t, "the question", output, func() bool { return strings.Count(output(), "password: ") == i+1 })
		if err := s.writeInput([]byte("wrong\r")); err != nil {
			t.Fatal(err)
		}
	}
	answerDialog(t, s, output, "right")
	eventually(t, "the shell", output, func() bool { return strings.Contains(output(), "shell$ ") })
	events, _ := server.log()
	want := []string{"password al old", "password al wrong", "password al wrong", "keyboard-interactive al right", "in al"}
	if !slices.Equal(events, want) {
		t.Errorf("the server saw %q, want %q", events, want)
	}
}

// A canceled password prompt must not be followed by the dialog.
func TestBuiltinCanceledPassword(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password", "keyboard-interactive")
	w := sshWorkspace(t, map[string]string{"box": "old"}, storage.Data{KnownHosts: []storage.KnownHost{server.known()}})
	b := w.builtinBackend(
		func(context.Context, string, bool) (string, bool) { return "", false },
		func(context.Context, string, bool) (string, bool) { t.Error("dialog after cancel"); return "", false })
	_, err := b.Dial(t.Context(), tr.Options{Host: server.host, Port: server.port, User: "al", Credentials: [3]string{"box"}})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if events, _ := server.log(); !slices.Equal(events, []string{"password al old"}) {
		t.Fatal(events)
	}
}

func TestBuiltinSavedSecretOrder(t *testing.T) {
	w := sshWorkspace(t, map[string]string{"host": "one", "same": "one", "identity": "two"}, storage.Data{})
	var asked []bool
	var dialogs int
	b := w.builtinBackend(
		func(_ context.Context, _ string, again bool) (string, bool) {
			asked = append(asked, again)
			return "typed", true
		},
		func(context.Context, string, bool) (string, bool) { dialogs++; return "code", true })
	first := tr.Options{User: "al", Host: "first", Port: 22, Credentials: [3]string{"host", "identity"}}
	second := tr.Options{User: "al", Host: "second", Port: 22, Credentials: [3]string{"host", "same"}}
	secret := func(o tr.Options, want string) {
		t.Helper()
		if got, err := b.Secret(t.Context(), o, false); err != nil || got != want {
			t.Fatalf("%s: %q, %v, want %q", o.Host, got, err, want)
		}
	}
	challenge := func(o tr.Options, question, want string) {
		t.Helper()
		if got, err := b.Challenge(t.Context(), o, "", question, false); err != nil || got != want {
			t.Fatalf("%q: %q, %v, want %q", question, got, err, want)
		}
	}
	challenge(first, "Verification code: ", "code")
	secret(first, "one")
	challenge(first, "Password for al@first:", "two")
	secret(first, "typed")
	secret(second, "one")
	secret(second, "typed")
	challenge(first, "Verification code: ", "code")
	if !slices.Equal(asked, []bool{true, true}) || dialogs != 2 {
		t.Fatal(asked, dialogs)
	}

	alone := w.builtinBackend(nil, nil)
	if got, err := alone.Challenge(t.Context(), first, "", "Password:", false); err != nil || got != "one" {
		t.Fatal(got, err)
	}
	if got, err := alone.Secret(t.Context(), first, false); err != nil || got != "two" {
		t.Fatal(got, err)
	}
	for _, again := range []func() (string, error){
		func() (string, error) { return alone.Secret(t.Context(), first, false) },
		func() (string, error) { return alone.Challenge(t.Context(), first, "", "Password:", false) },
	} {
		if _, err := again(); err == nil || err.Error() != "the saved password was rejected" {
			t.Fatal(err)
		}
	}
	if _, err := alone.Secret(t.Context(), tr.Options{User: "al", Host: "none"}, false); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestBuiltinAgent(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix socket fixture")
	}
	socket := filepath.Join(t.TempDir(), "agent")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	t.Setenv("SSH_AUTH_SOCK", socket)
	keys := agent.NewKeyring()
	_, private, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err = keys.Add(agent.AddedKey{PrivateKey: private}); err != nil {
		t.Fatal(err)
	}
	go func() {
		c, e := ln.Accept()
		if e == nil {
			defer c.Close()
			agent.ServeAgent(keys, c)
		}
	}()
	server := startSSHServer(t, "127.0.0.1", "publickey")
	b := builtin.Backend{Verify: func(_ context.Context, o tr.Options, addr net.Addr, key ssh.PublicKey) error {
		return verifyBuiltin(o, addr, key, []storage.KnownHost{server.known()}, nil)
	}}
	c, err := b.Dial(t.Context(), tr.Options{Host: server.host, Port: server.port, User: "al", Agent: true})
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func checkForwarding(t *testing.T, user string, port uint16, key string, hostKey []byte) {
	pub, _, _, _, err := ssh.ParseAuthorizedKey(hostKey)
	if err != nil {
		t.Fatal(err)
	}
	b := builtin.Backend{Verify: func(_ context.Context, _ tr.Options, _ net.Addr, k ssh.PublicKey) error {
		if !bytes.Equal(k.Marshal(), pub.Marshal()) {
			return errors.New("wrong key")
		}
		return nil
	}, Secret: func(context.Context, tr.Options, bool) (string, error) { return "pass phrase", nil }}
	listen := func() net.Listener {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		return l
	}
	target := listen()
	defer target.Close()
	go func() {
		for {
			c, err := target.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	for _, kind := range []string{"local", "remote", "dynamic"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			l := listen()
			bind := l.Addr().String()
			o := tr.Options{Host: "127.0.0.1", Port: port, User: user, KeyPath: key, Rule: &tr.Forward{Kind: kind, Bind: bind, Destination: target.Addr().String()}}
			if kind == "local" {
				if f, err := b.Forward(t.Context(), o, io.Discard); err == nil {
					f.Close()
					t.Fatal("occupied port accepted")
				}
			}
			l.Close()
			f, err := b.Forward(t.Context(), o, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			c, err := net.DialTimeout("tcp", bind, 3*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			c.SetDeadline(time.Now().Add(5 * time.Second))
			if kind == "dynamic" {
				port := target.Addr().(*net.TCPAddr).Port
				req := append([]byte{5, 1, 0, 5, 1, 0, 3, 9}, []byte("localhost")...)
				if _, err = c.Write(append(req, byte(port>>8), byte(port))); err != nil {
					t.Fatal(err)
				}
				var reply [12]byte
				if _, err = io.ReadFull(c, reply[:]); err != nil || !bytes.Equal(reply[:4], []byte{5, 0, 5, 0}) {
					t.Fatal(err, reply)
				}
			}
			if _, err = c.Write([]byte("ping")); err != nil {
				t.Fatal(err)
			}
			buf := make([]byte, 4)
			if _, err = io.ReadFull(c, buf); err != nil || string(buf) != "ping" {
				t.Fatal(err, buf)
			}
			f.Close()
			f.Wait()
			if _, err = c.Read(buf); err == nil {
				t.Fatal("connection survived close")
			}
		})
	}
}

func TestNativeDiscovery(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	host := server.saved("box")
	host.SSHEngine = "builtin"
	if err = store.Update(func(d *storage.Data) error { d.Hosts = []storage.Host{host}; return nil }); err != nil {
		t.Fatal(err)
	}
	w := workspace{store: store}
	tempHome(t)
	t.Setenv("PATH", t.TempDir())
	keys, err := w.scanSavedHost(t.Context(), host.ID)
	if err != nil || len(keys) != 1 || keys[0].Key != server.key || keys[0].Port != host.Port {
		t.Fatal(keys, err)
	}
	if events, _ := server.log(); len(events) != 0 || len(store.Snapshot().KnownHosts) != 0 {
		t.Fatal("scan authenticated or changed trust")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = w.scanSavedHost(ctx, host.ID); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestDiscoverThroughJump(t *testing.T) {
	via := startSSHServer(t, "127.0.0.1", "password")
	end := startSSHServer(t, "127.0.0.1", "password")
	hop, box := via.saved("gateway"), end.saved("box")
	hop.SSHEngine, box.SSHEngine, box.JumpID = "builtin", "builtin", &hop.ID
	w := sshWorkspace(t, map[string]string{hop.ID: "right", box.ID: "unused"}, storage.Data{Hosts: []storage.Host{hop, box}, KnownHosts: []storage.KnownHost{via.known()}})

	keys, err := w.scanSavedHost(t.Context(), box.ID)
	if err != nil || len(keys) != 1 || keys[0].Key != end.key {
		t.Fatal(keys, err)
	}
	if events, _ := via.log(); len(events) != 2 {
		t.Fatal(events)
	}
	if events, _ := end.log(); len(events) != 0 {
		t.Fatal(events)
	}
}

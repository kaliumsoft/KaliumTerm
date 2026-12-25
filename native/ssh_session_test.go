package native

import (
	"cmp"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"kaliumterm/storage"
)

// testSSHServer is an SSH server that takes the password "right" or a key,
// shows a shell prompt and forwards connections, as a jump host does.
type testSSHServer struct {
	host string
	port uint16
	key  string // its host key, as in known hosts
	rsa  string // its second host key, with the method "rsa-host-key"

	mu     sync.Mutex
	events []string // logins and tries, in order
	typed  string   // what the shell received
	conns  []net.Conn
	secret string // the password it takes; "right" by default
}

func (p *testSSHServer) note(event string) {
	p.mu.Lock()
	p.events = append(p.events, event)
	p.mu.Unlock()
}

func (p *testSSHServer) log() ([]string, string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.events), p.typed
}

// drop ends the connections as a server that goes away does.
func (p *testSSHServer) drop() {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, conn := range p.conns {
		_ = conn.Close()
	}
}

// startSSHServer serves on host with the login methods named: "password",
// "keyboard-interactive" and "publickey". "rsa-host-key" adds an RSA host key.
func startSSHServer(t *testing.T, host string, methods ...string) *testSSHServer {
	t.Helper()
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(private)
	if err != nil {
		t.Fatal(err)
	}
	p := &testSSHServer{host: host, key: "ssh-ed25519 " + base64.StdEncoding.EncodeToString(signer.PublicKey().Marshal())}
	check := func(user, method, password string) (*ssh.Permissions, error) {
		p.note(method + " " + user + " " + password)
		if password == cmp.Or(p.secret, "right") {
			return nil, nil
		}
		return nil, errors.New("denied")
	}
	config := &ssh.ServerConfig{}
	if slices.Contains(methods, "password") {
		config.PasswordCallback = func(c ssh.ConnMetadata, password []byte) (*ssh.Permissions, error) {
			return check(c.User(), "password", string(password))
		}
	}
	if slices.Contains(methods, "keyboard-interactive") {
		config.KeyboardInteractiveCallback = func(c ssh.ConnMetadata, ask ssh.KeyboardInteractiveChallenge) (*ssh.Permissions, error) {
			answers, err := ask("", "", []string{"Password: "}, []bool{false})
			if err != nil {
				return nil, err
			}
			return check(c.User(), "keyboard-interactive", answers[0])
		}
	}
	if slices.Contains(methods, "publickey") {
		config.PublicKeyCallback = func(ssh.ConnMetadata, ssh.PublicKey) (*ssh.Permissions, error) { return nil, nil }
	}
	config.AddHostKey(signer)
	if slices.Contains(methods, "rsa-host-key") {
		private, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		signer, err := ssh.NewSignerFromKey(private)
		if err != nil {
			t.Fatal(err)
		}
		config.AddHostKey(signer)
		p.rsa = "ssh-rsa " + base64.StdEncoding.EncodeToString(signer.PublicKey().Marshal())
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(host, "0"))
	if err != nil {
		t.Skipf("cannot listen on %s: %v", host, err)
	}
	t.Cleanup(func() { _ = listener.Close(); p.drop() })
	p.port = uint16(listener.Addr().(*net.TCPAddr).Port)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			p.mu.Lock()
			p.conns = append(p.conns, conn)
			p.mu.Unlock()
			go p.serve(conn, config)
		}
	}()
	return p
}

func (p *testSSHServer) serve(conn net.Conn, config *ssh.ServerConfig) {
	defer func() {
		conn.Close()
		p.mu.Lock()
		p.conns = slices.DeleteFunc(p.conns, func(c net.Conn) bool { return c == conn })
		p.mu.Unlock()
	}()
	server, channels, requests, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	p.note("in " + server.User())
	go ssh.DiscardRequests(requests)
	for request := range channels {
		if request.ChannelType() == "direct-tcpip" {
			var to struct {
				Host   string
				Port   uint32
				Origin string
				From   uint32
			}
			_ = ssh.Unmarshal(request.ExtraData(), &to)
			target, err := net.Dial("tcp", net.JoinHostPort(to.Host, strconv.Itoa(int(to.Port))))
			if err != nil {
				_ = request.Reject(ssh.ConnectionFailed, err.Error())
				continue
			}
			channel, requests, _ := request.Accept()
			go ssh.DiscardRequests(requests)
			go func() { _, _ = io.Copy(target, channel); _ = target.Close() }()
			go func() { _, _ = io.Copy(channel, target); _ = channel.Close() }()
			continue
		}
		channel, requests, _ := request.Accept()
		go func() {
			for r := range requests {
				_ = r.Reply(true, nil)
				if r.Type == "subsystem" {
					f := &fakeSFTPServer{maxRead: sftpChunkSize, files: map[string][]byte{}, modes: map[string]uint32{}, handles: map[string]string{}, dirs: map[string]bool{}, links: map[string]bool{}, read: map[string]bool{}}
					go f.serve(channel)
				}
				if r.Type == "shell" {
					go p.shell(channel)
				}
			}
		}()
	}
}
func (p *testSSHServer) shell(channel ssh.Channel) {
	fmt.Fprint(channel, "shell$ ")
	buffer := make([]byte, 1024)
	for {
		n, err := channel.Read(buffer)
		p.mu.Lock()
		p.typed += string(buffer[:n])
		p.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// tempHome keeps the developer's ~/.ssh out of a test and returns its place.
func tempHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows
	return filepath.Join(home, ".ssh")
}

// sshWorkspace has the system's ssh without the user's configuration and
// keys, a keychain that holds secrets by record ID, and data.
func sshWorkspace(t *testing.T, secrets map[string]string, data storage.Data) *workspace {
	t.Helper()
	client, err := exec.LookPath("ssh")
	if err != nil || runtime.GOOS != "linux" {
		t.Skip("needs OpenSSH on Linux")
	}
	tempHome(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "config"), "Host *\nIdentityAgent none\nIdentitiesOnly yes\nIdentityFile none\n", 0o600)
	writeFile(t, filepath.Join(dir, "bin", "ssh"), "#!/bin/sh\nexec "+client+" -F "+filepath.Join(dir, "config")+" \"$@\"\n", 0o755)
	tool := "#!/bin/sh\n[ \"$1\" = lookup ] || exit 0\ncase \"$*\" in\n"
	for id, secret := range secrets {
		tool += "*'" + id + "'*) printf %s '" + secret + "';;\n"
	}
	writeFile(t, filepath.Join(dir, "bin", "secret-tool"), tool+"*) exit 1;;\nesac\n", 0o755)
	t.Setenv("PATH", filepath.Join(dir, "bin")+":"+os.Getenv("PATH"))
	store, err := storage.OpenStore(filepath.Join(dir, "data"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(d *storage.Data) error {
		d.Hosts, d.Identities, d.Keys, d.Snippets, d.KnownHosts = data.Hosts, data.Identities, data.Keys, data.Snippets, data.KnownHosts
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	return &workspace{ctx: t.Context(), sessions: map[string]*session{}, store: store}
}

func (p *testSSHServer) saved(id string) storage.Host {
	return storage.Host{ID: id, Protocol: storage.ProtocolSSH, Label: id, Address: p.host, Port: p.port, Username: "al"}
}

func (p *testSSHServer) known() storage.KnownHost {
	return storage.KnownHost{Host: p.host, Port: p.port, Key: p.key}
}

func openTestSession(t *testing.T, w *workspace, host string) (s *session, output func() string) {
	t.Helper()
	info, err := w.createSession(sessionOptions{HostID: host})
	if err != nil {
		t.Fatal(err)
	}
	s = w.lookup(info.ID)
	t.Cleanup(func() { s.cancel(); <-s.done })
	return s, func() string { s.mu.Lock(); defer s.mu.Unlock(); return string(s.output) }
}

func eventually(t *testing.T, what string, output func() string, ok func() bool) {
	t.Helper()
	for range 1500 {
		if ok() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out: %s\n%q", what, output())
}

func ended(t *testing.T, s *session, output func() string) {
	t.Helper()
	eventually(t, "the end of the session", output, func() bool {
		select {
		case <-s.done:
			return true
		default:
			return false
		}
	})
}

func TestSSHDropIsInterrupted(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	refused := server.saved("refused")
	refused.Port = 1
	w := sshWorkspace(t, map[string]string{"box": "right"},
		storage.Data{Hosts: []storage.Host{server.saved("box"), refused}, KnownHosts: []storage.KnownHost{server.known()}})
	s, output := openTestSession(t, w, "box")
	eventually(t, "the shell", output, func() bool { return strings.Contains(output(), "shell$ ") })
	server.drop() // ssh's message follows the prompt on its line
	ended(t, s, output)
	if !s.interrupted {
		t.Errorf("a dropped connection is not interrupted: %q", output())
	}
	s, output = openTestSession(t, w, "refused")
	ended(t, s, output)
	if !s.interrupted {
		t.Errorf("a refused connection is not interrupted: %q", output())
	}
}

func TestSavedPasswordAnswersOnce(t *testing.T) {
	for _, method := range []string{"password", "keyboard-interactive"} {
		t.Run(method, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", method)
			w := sshWorkspace(t, map[string]string{"good": "right", "stale": "old"},
				storage.Data{Hosts: []storage.Host{server.saved("good"), server.saved("stale")}, KnownHosts: []storage.KnownHost{server.known()}})
			_, output := openTestSession(t, w, "good")
			eventually(t, "the saved password", output, func() bool { return strings.Contains(output(), "shell$ ") })

			s, output := openTestSession(t, w, "stale")
			eventually(t, "the question", output, func() bool { return strings.HasSuffix(strings.ToLower(output()), "password: ") })
			if _, ok := s.loggedIn(); ok {
				t.Fatal("logged in at the question")
			}
			if err := s.writeInput([]byte("\x1b[200~righx\x7ft\x1b[201~\x1b[A\r")); err != nil {
				t.Fatal(err)
			}
			eventually(t, "the typed password", output, func() bool { return strings.Contains(output(), "shell$ ") })
			if strings.Contains(output(), "righ") {
				t.Errorf("the password is shown: %q", output())
			}
			events, _ := server.log()
			want := []string{method + " al right", "in al", method + " al old", method + " al right", "in al"}
			if !slices.Equal(events, want) {
				t.Errorf("the server saw %q, want %q", events, want)
			}
			if secrets, ok := s.loggedIn(); !ok || len(secrets) != 1 {
				t.Errorf("SFTP cannot use the typed password: %v, %v", secrets, ok)
			}
			if err := s.writeInput([]byte("ls\r")); err != nil {
				t.Fatal(err)
			}
			eventually(t, "input after the login", output, func() bool { _, typed := server.log(); return typed == "ls\r" })
		})
	}
}

func TestCtrlCEndsLogin(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	w := sshWorkspace(t, map[string]string{"box": "old"}, storage.Data{Hosts: []storage.Host{server.saved("box")}, KnownHosts: []storage.KnownHost{server.known()}})
	s, output := openTestSession(t, w, "box")
	eventually(t, "the question", output, func() bool { return strings.HasSuffix(output(), "password: ") })
	if err := s.writeInput([]byte{3}); err != nil {
		t.Fatal(err)
	}
	ended(t, s, output)
	if s.interrupted {
		t.Error("a canceled login connects again")
	}
}

// ssh asks with the host name of an alias.
func TestAliasUsesSavedPassword(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	host := server.saved("box")
	host.Address = "alias"
	w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()}})
	client, err := exec.LookPath("ssh")
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(filepath.Dir(filepath.Dir(client)), "config")
	writeFile(t, config, "Host alias\nHostName 127.0.0.1\nHost *\nIdentityAgent none\nIdentitiesOnly yes\nIdentityFile none\n", 0o600)
	_, output := openTestSession(t, w, "box")
	eventually(t, "the login", output, func() bool { return strings.Contains(output(), "shell$ ") })
}

func TestIPv6Host(t *testing.T) {
	server := startSSHServer(t, "::1", "password")
	w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{Hosts: []storage.Host{server.saved("box")}, KnownHosts: []storage.KnownHost{server.known()}})
	_, output := openTestSession(t, w, "box")
	eventually(t, "the login", output, func() bool { return strings.Contains(output(), "shell$ ") })
	for address, want := range map[string]string{"::1": "::1", "me@[2001:db8::1]": "me@2001:db8::1"} {
		options := sessionOptions{Protocol: "ssh", Address: address}
		if err := w.prepareSession(&options); err != nil || options.Destination != want {
			t.Errorf("quick connect to %q: %q, %v", address, options.Destination, err)
		}
	}
	for _, bad := range []string{"-oProxyCommand=x", "a:b", "al@:", "::1 x"} {
		if _, _, err := (sessionOptions{Destination: bad}).command(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestSnippetWaitsForTypedPassword(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	host, snippet := server.saved("box"), "snippet"
	host.StartupSnippet = &snippet
	w := sshWorkspace(t, nil, storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()},
		Snippets: []storage.Snippet{{ID: snippet, Name: "attach", Script: "tmux attach"}}})
	s, output := openTestSession(t, w, "box")
	eventually(t, "ssh's question", output, func() bool { return strings.HasSuffix(output(), "password: ") })
	if err := s.writeInput([]byte("right\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "the snippet", output, func() bool { _, typed := server.log(); return typed == "tmux attach\r" })
}

// TestJumpHostLogin connects through two jump hosts: one with an identity
// and its encrypted key, one with a saved password. No key but the first
// host's is known at first.
func TestJumpHostLogin(t *testing.T) {
	first, second := startSSHServer(t, "127.0.0.1", "publickey"), startSSHServer(t, "127.0.0.1", "password")
	server := startSSHServer(t, "127.0.0.1", "password")
	server.secret = "target" // with the same user and address, only the port differs
	_, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := ssh.MarshalPrivateKeyWithPassphrase(private, "", []byte("phrase"))
	if err != nil {
		t.Fatal(err)
	}
	identity, key, one, two := "identity", strings.Repeat("a", 32), "one", "two"
	hop1, hop2, box := first.saved(one), second.saved(two), server.saved("box")
	hop1.Username, hop1.IdentityID = "", &identity
	hop2.JumpID, box.JumpID = &one, &two
	w := sshWorkspace(t, map[string]string{key: "phrase", two: "right", "box": "target"}, storage.Data{Hosts: []storage.Host{hop1, hop2, box},
		Identities: []storage.Identity{{ID: identity, Username: "ops", KeyID: &key}}, KnownHosts: []storage.KnownHost{first.known()}})
	if err := w.store.WriteKey(key, pem.EncodeToMemory(block)); err != nil {
		t.Fatal(err)
	}
	for _, unknown := range []*testSSHServer{second, server} {
		s, output := openTestSession(t, w, "box")
		ended(t, s, output)
		problem, found := detectHostKeyProblem([]byte(output()))
		if !found || problem.Port != unknown.port {
			t.Fatalf("host key problem %+v, %v: %q", problem, found, output())
		}
		keys, err := w.scanForProblem(t.Context(), problem, s.prepared)
		if err != nil || len(keys) != 1 || keys[0].Key != unknown.key {
			t.Fatalf("scanned %+v, %v", keys, err)
		}
		// SFTP finds the same problem.
		files := w.newFileSession(t.Context(), fileTarget{Host: "box"})
		_, _, err = files.list("")
		files.Close()
		var sftp *hostKeyError
		if !errors.As(err, &sftp) || sftp.problem != problem {
			t.Fatalf("SFTP: %v", err)
		}
		if _, err := w.trustHostKeys(problem.Host, problem.Port, keys, false); err != nil {
			t.Fatal(err)
		}
	}
	_, output := openTestSession(t, w, "box")
	eventually(t, "the login", output, func() bool { return strings.Contains(output(), "shell$ ") })
	if events, _ := first.log(); events[len(events)-1] != "in ops" {
		t.Errorf("the first jump host saw %q", events)
	}
	if events, _ := second.log(); events[len(events)-1] != "in al" || slices.Contains(events, "password al target") {
		t.Errorf("the second jump host saw %q", events)
	}
	if events, _ := server.log(); slices.Contains(events, "password al right") {
		t.Errorf("the server saw %q", events)
	}
	if keys, err := w.scanSavedHost(context.Background(), "box"); err != nil || len(keys) != 1 || keys[0].Key != server.key {
		t.Errorf("Verify keys: %+v, %v", keys, err)
	}
}

func TestSSHCompatibility(t *testing.T) {
	t.Run("builtin", func(t *testing.T) { checkSSHSession(t, func(h *storage.Host) { h.SSHEngine = "builtin" }) })
	t.Run("openssh", func(t *testing.T) { checkSSHSession(t, func(h *storage.Host) {}) })
}

func checkSSHSession(t *testing.T, configure func(*storage.Host)) {
	server := startSSHServer(t, "127.0.0.1", "password")
	host := server.saved("box")
	configure(&host)
	w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()}})
	s, output := openTestSession(t, w, "box")
	eventually(t, "shell", output, func() bool { return strings.Contains(output(), "shell$ ") })
	if err := s.resize(40, 100); err != nil {
		t.Fatal(err)
	}
	if err := s.writeInput([]byte("echo café\r")); err != nil {
		t.Fatal(err)
	}
	eventually(t, "input", output, func() bool { _, typed := server.log(); return strings.Contains(typed, "café") })
	server.drop()
	ended(t, s, output)
	if !s.interrupted {
		t.Fatal("lost transport did not trigger reconnect")
	}
}

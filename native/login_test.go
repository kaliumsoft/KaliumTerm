package native

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// ssh starts the test binary to ask for passwords, as it does KaliumTerm.
func TestMain(m *testing.M) {
	if runAskpass() || runJump() {
		return
	}
	os.Exit(m.Run())
}

func TestLoginState(t *testing.T) {
	const ask = "me@box.test's password:"
	for _, test := range []struct {
		output, prompt string
		connected      bool
	}{
		{"", "", false},
		{"\x1b]0;C:\\ssh.exe\x07\x1b[?25l", "", false},
		{"** WARNING: connection is not using a post-quantum key exchange algorithm.\r\n", "", false},
		{ask + " ", ask, false},
		{"Banner\r\n" + ask + " ", ask, false},
		{ask + " \r\n", "", false},
		{ask + " \r\nPermission denied, please try again.\r\n" + ask + " ", ask, false},
		{"Permission denied, please try again.\x1b[2;1H" + ask + "\x1b[?25h ", ask, false},
		{"(me@box.test) Verification code: ", "(me@box.test) Verification code:", false},
		{"Enter passphrase for key '/k': ", "Enter passphrase for key '/k':", false},
		{ask + " \r\nme@box:~$ ", "", true},
		{"me@box:~$ ", "", true},
	} {
		if prompt, connected := loginState([]byte(test.output)); prompt != test.prompt || connected != test.connected {
			t.Errorf("%q: %q, %v", test.output, prompt, connected)
		}
	}
}

func TestSessionRemembersTypedPassword(t *testing.T) {
	s := &session{login: &sshLogin{}}
	fmt.Fprint(s, "me@box.test's password: ")
	for _, key := range []string{"s", "x", "\x7f", "3", "é", "\b", " t\r"} {
		s.noteInput([]byte(key))
	}
	if _, ok := s.loggedIn(); ok {
		t.Fatal("connected before the server answered")
	}
	fmt.Fprint(s, "\r\nme@box:~$ ")
	s.noteInput([]byte("ssh other\r"))
	fmt.Fprint(s, "\r\nme@other.test's password: ")
	s.noteInput([]byte("private\r"))
	secrets, ok := s.loggedIn()
	if !ok || len(secrets) != 1 || secrets["me@box.test's password:"] != "s3 t" {
		t.Fatalf("%q, %v", secrets, ok)
	}

	code := &session{login: &sshLogin{}}
	fmt.Fprint(code, "(me@box.test) Verification code: ")
	code.noteInput([]byte("123456\r"))
	if len(code.login.secrets) != 0 {
		t.Fatal("remembered a one-time code")
	}
}

func TestAskpassNeedsToken(t *testing.T) {
	env, err := serveAskpass(t.Context(), func(askpassRequest) (string, bool) { return "s3cret", true })
	if err != nil {
		t.Fatal(err)
	}
	address := ""
	for _, entry := range env {
		if value, ok := strings.CutPrefix(entry, "KALIUMTERM_ASKPASS_ADDRESS="); ok {
			address = value
		}
	}
	t.Setenv("KALIUMTERM_ASKPASS_TOKEN", "wrong")
	if secret, ok := askApp(address, "x"); ok || secret != "" {
		t.Fatal("answered without the token")
	}
}

// TestLoginWithOpenSSH logs in to a real sshd with a key that has a
// passphrase: in a terminal, then over SFTP with what was typed there, and
// over SFTP with a wrong and a right answer to its own prompt.
func TestLoginWithOpenSSH(t *testing.T) {
	const sshd = "/usr/sbin/sshd"
	client, err := exec.LookPath("ssh")
	if err != nil || runtime.GOOS != "linux" || !fileExists(sshd) {
		t.Skip("needs OpenSSH's client and server on Linux")
	}
	me, err := user.Current()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	path := func(name string) string { return filepath.Join(dir, name) }
	run := func(name string, args ...string) {
		t.Helper()
		if output, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, output)
		}
	}
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "", "-f", path("host"))
	run("ssh-keygen", "-q", "-t", "ed25519", "-N", "pass phrase", "-f", path("key"))
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	hostKey, _ := os.ReadFile(path("host.pub"))
	writeFile(t, path("known"), fmt.Sprintf("[127.0.0.1]:%d %s", port, hostKey), 0o600)
	writeFile(t, path("sshd_config"), fmt.Sprintf("ListenAddress 127.0.0.1\nPort %d\nHostKey %s\nAuthorizedKeysFile %s\nStrictModes no\nUsePAM no\nPidFile none\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nSubsystem sftp internal-sftp\n",
		port, path("host"), path("key.pub")), 0o600)
	writeFile(t, path("config"), fmt.Sprintf("Host *\nIdentityFile %s\nIdentitiesOnly yes\nIdentityAgent none\nUserKnownHostsFile %s\n", path("key"), path("known")), 0o600)
	writeFile(t, path("bin/ssh"), fmt.Sprintf("#!/bin/sh\nexec %s -F %s \"$@\"\n", client, path("config")), 0o755)
	t.Setenv("PATH", path("bin")+":"+os.Getenv("PATH"))
	server := exec.Command(sshd, "-D", "-e", "-f", path("sshd_config"))
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = server.Process.Kill(); _ = server.Wait() })
	until := func(what string, ok func() bool) {
		t.Helper()
		for range 1000 {
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("timed out: " + what)
	}
	until("sshd", func() bool {
		conn, err := net.Dial("tcp", fmt.Sprintf("127.0.0.1:%d", port))
		if err == nil {
			_ = conn.Close()
		}
		return err == nil
	})

	checkForwarding(t, me.Username, uint16(port), path("key"), hostKey)
	w := &workspace{ctx: t.Context(), sessions: map[string]*session{}}
	target := fileTarget{Destination: me.Username + "@127.0.0.1", Port: uint16(port)}
	options, err := w.prepareFileTarget(target)
	if err != nil {
		t.Fatal(err)
	}
	if os.Getenv("KALIUMTERM_MEASURE_SFTP") == "1" {
		measureSFTP(t, w, target, path("key"), hostKey, dir)
	}
	info, err := w.create(w.ctx, options, options, false)
	if err != nil {
		t.Fatal(err)
	}
	s := w.sessions[info.ID]
	output := func() string { s.mu.Lock(); defer s.mu.Unlock(); return string(s.output) }
	until("the terminal's prompt", func() bool { return strings.Contains(output(), "Enter passphrase") })
	if _, ok := s.loggedIn(); ok {
		t.Fatal("connected at the prompt")
	}
	if err := s.writeInput([]byte("pass phrase\r")); err != nil {
		t.Fatal(err)
	}
	until("the terminal's login", func() bool { _, ok := s.loggedIn(); return ok })
	secrets, _ := s.loggedIn()
	s.cancel()

	reuse := w.newFileSession(t.Context(), target)
	defer reuse.Close()
	reuse.secrets = secrets
	reuse.ask = func(context.Context, string, bool) (string, bool) { t.Error("asked again"); return "", false }
	if _, entries, err := reuse.list(dir); err != nil || len(entries) == 0 {
		t.Fatalf("reused login: %v", err)
	}

	var again []bool
	asked := w.newFileSession(t.Context(), target)
	defer asked.Close()
	asked.ask = func(_ context.Context, _ string, retry bool) (string, bool) {
		again = append(again, retry)
		return []string{"wrong", "pass phrase"}[min(len(again)-1, 1)], true
	}
	if _, _, err := asked.list(dir); err != nil || fmt.Sprint(again) != "[false true]" {
		t.Fatalf("asked login: %v, %v", err, again)
	}
	// It connects again without asking.
	asked.drop(asked.conn)
	if _, _, err := asked.list(dir); err != nil || len(again) != 2 {
		t.Fatalf("second login: %v, %v", err, again)
	}

	canceled := w.newFileSession(t.Context(), target)
	defer canceled.Close()
	canceled.ask = func(context.Context, string, bool) (string, bool) { return "", false }
	if _, _, err := canceled.list(dir); err == nil || !strings.Contains(err.Error(), "Login canceled") {
		t.Fatalf("canceled login: %v", err)
	}
}

func TestFilesWindowAsksForPassword(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: map[string]*session{}, store: store}, errNoTerminal)
	v := a.newFilesWindow(fileTarget{Destination: "box.test"}, "box")
	v.session, _ = fakeRemote(t)
	v.right.files = v.session
	tt := ui.NewTester(v.view, 1100, 700)
	t.Cleanup(tt.Close)
	wait := func(shown bool) {
		t.Helper()
		for range 300 {
			tt.Frame()
			if tt.HasText("Log in to box") == shown {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("prompt shown is not %v: %q", shown, tt.Texts())
	}
	wait(false)
	type reply struct {
		secret string
		ok     bool
	}
	replies := make(chan reply, 1)
	ask := func(ctx context.Context) {
		go func() {
			secret, ok := v.askSecret(ctx, "me@box.test's password:", false)
			replies <- reply{secret, ok}
		}()
		wait(true)
	}
	ask(t.Context())
	tt.Type(" s3cret ")
	tt.Frame()
	if strings.Contains(strings.Join(tt.Texts(), "\n"), "s3cret") {
		t.Fatal("the password is shown")
	}
	tt.Key(0, ui.KeyEnter)
	wait(false)
	if got := <-replies; got != (reply{" s3cret ", true}) || v.answer.Peek() != "" {
		t.Fatalf("answer %+v, kept %q", got, v.answer.Peek())
	}
	ctx, cancel := context.WithCancel(t.Context())
	ask(ctx)
	cancel() // the connection ended meanwhile
	wait(false)
	if got := <-replies; got.ok {
		t.Fatal("answered after the connection ended")
	}
}

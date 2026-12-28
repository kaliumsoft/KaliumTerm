package native

import (
	"context"
	"image/png"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestForwardStatus(t *testing.T) {
	w := &workspace{sessions: map[string]*session{}}
	check := func(want, wantReason string) {
		t.Helper()
		if state, reason, _ := w.forwardStatus("r"); state != want || reason != wantReason {
			t.Fatalf("got %q %q, want %q %q", state, reason, want, wantReason)
		}
	}
	check(forwardStopped, "")
	if err := w.claimForward("r"); err != nil {
		t.Fatal(err)
	}
	check(forwardConnecting, "")
	if w.claimForward("r") == nil {
		t.Fatal("started twice while starting")
	}
	s := &session{info: sessionInfo{ID: "1"}, reconnect: sessionOptions{RuleID: "r"}, ready: make(chan struct{}), sshProbe: []string{"-G"}}
	w.sessions["1"] = s
	w.releaseForward("r", nil)
	check(forwardConnecting, "")
	if w.claimForward("r") == nil {
		t.Fatal("started twice while running")
	}
	// The command line ssh can log is not the line its LocalCommand prints.
	_, _ = s.Write([]byte("debug3: expanded LocalCommand: echo KaliumTerm: port forwarding ready\r\n"))
	check(forwardConnecting, "")
	_, _ = s.Write([]byte("KaliumTerm: port forwarding ready\r\n"))
	_, _ = s.Write([]byte("more\r\n"))
	check(forwardRunning, "")
	s.closed = true
	check(forwardStopped, "")
	w.setForwardEnded("r", "")
	check(forwardEnded, "")
	w.setForwardEnded("r", "refused")
	check(forwardFailed, "refused")
	if err := w.claimForward("r"); err != nil { // a dead session does not block
		t.Fatal(err)
	}
	w.releaseForward("r", nil)
	check(forwardStopped, "")
}

func TestRuleRoute(t *testing.T) {
	data := storage.Data{Hosts: []storage.Host{{ID: "h", Label: "web"}}}
	for kind, want := range map[string]string{
		"Local":   "Local · 127.0.0.1:8080 → localhost:80 · via web",
		"Remote":  "Remote · server listens on 127.0.0.1:8080 → localhost:80 from this computer · via web",
		"Dynamic": "Dynamic · SOCKS5 on 127.0.0.1:8080 · via web",
	} {
		data.Rules = []storage.Rule{{ID: "r", Kind: kind, HostID: "h", BindPort: 8080, DestHost: "localhost", DestPort: 80}}
		if got := ruleRoute(data, "r"); got != want {
			t.Errorf("%s: %q, want %q", kind, got, want)
		}
	}
}

func freePort(t *testing.T) uint16 {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	_, port, _ := net.SplitHostPort(l.Addr().String())
	n, _ := strconv.Atoi(port)
	return uint16(n)
}

// Both engines, from the Library: start, running, no second start, stop, and
// a failure with its reason. KALIUMTERM_SHOT names a folder for screenshots.
func TestLibraryForwards(t *testing.T) {
	for _, engine := range []string{"builtin", "openssh"} {
		t.Run(engine, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", "password")
			host := server.saved("box")
			if engine == "builtin" {
				host.SSHEngine = engine
			}
			w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{
				Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()},
			})
			busy, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer busy.Close()
			taken := uint16(busy.Addr().(*net.TCPAddr).Port)
			port := freePort(t)
			if err := w.store.Update(func(d *storage.Data) error {
				d.Rules = []storage.Rule{
					{ID: "web", Label: "web", Kind: "Local", HostID: "box", BindAddress: "127.0.0.1", BindPort: port, DestHost: "localhost", DestPort: 80},
					{ID: "socks", Label: "socks", Kind: "Dynamic", HostID: "box", BindAddress: "127.0.0.1", BindPort: freePort(t)},
					{ID: "taken", Label: "taken", Kind: "Local", HostID: "box", BindAddress: "127.0.0.1", BindPort: taken, DestHost: "localhost", DestPort: 80},
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			a := newNativeApp(w, errNoTerminal)
			tt := ui.NewTester(a.view, 1100, 700)
			defer tt.Close()
			library := func() {
				a.update(func() {
					a.library.collection.Set(collectionByKey("rules").title)
					a.library.open.Set(true)
				})
				tt.Frame()
			}
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatal(err, tt.Texts())
				}
				tt.Frame()
			}
			state := func(id, want string) {
				t.Helper()
				waitFor(t, tt, id+" "+want, func() bool { return a.forwardState(id).label == want })
				tt.Frame()
			}

			library()
			click("Start web")
			waitFor(t, tt, "tab", func() bool { return len(a.tabs.Peek()) == 1 })
			state("web", forwardRunning)
			if _, err := w.createSession(sessionOptions{RuleID: "web"}); err == nil {
				t.Fatal("started twice")
			}
			library()
			click("Start taken")
			waitFor(t, tt, "tab", func() bool { return len(a.tabs.Peek()) == 2 })
			state("taken", forwardFailed)
			if reason := a.forwardState("taken").reason; !strings.Contains(strings.ToLower(reason), "address already in use") {
				t.Fatalf("reason: %q", reason)
			}
			library()
			if !tt.HasText(forwardRunning) || !tt.HasText(forwardFailed) || !tt.HasText(forwardStopped) {
				t.Fatalf("statuses: %q", tt.Texts())
			}
			for _, label := range []string{"Delete web", "Edit web"} {
				if button, ok := tt.AccessByRole(ui.RoleButton, label); !ok || !button.Disabled {
					t.Fatalf("%s is enabled", label)
				}
			}
			if dir := os.Getenv("KALIUMTERM_SHOT"); dir != "" {
				f, err := os.Create(filepath.Join(dir, "forwards-"+engine+".png"))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
			web := a.forwardState("web").tab.s
			click("Stop web")
			click("Confirm close")
			state("web", forwardStopped)
			<-web.done // its log is written
			if len(a.tabs.Peek()) != 1 {
				t.Fatal("stop left the tab")
			}
			waitFor(t, tt, "start button", func() bool {
				_, ok := tt.AccessByRole(ui.RoleButton, "Start web")
				return ok
			})
		})
	}
}

func TestTN3270Forward(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	host := server.saved("box")
	host.SSHEngine = "builtin"
	target := tn3270Listener(t)
	port := freePort(t)
	rule := storage.Rule{ID: "tk5", Kind: "Local", HostID: host.ID, BindAddress: "127.0.0.1", BindPort: port, DestHost: "127.0.0.1", DestPort: target}
	busy := rule
	busy.ID, busy.BindPort = "busy", target
	w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()}})
	if err := w.store.Update(func(d *storage.Data) error { d.Rules = []storage.Rule{rule, busy}; return nil }); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	options := sessionOptions{Protocol: "3270", Address: "127.0.0.1", Port: port, ForwardID: "missing"}
	if _, err := w.openSession(ctx, options, false, nil); err == nil || !strings.Contains(err.Error(), "forwarding rule not found") {
		t.Fatalf("missing forward: %v", err)
	}
	closeSession := func(id string) {
		s := w.lookup(id)
		if err := w.closeSession(id); err != nil {
			t.Error(err)
			return
		}
		<-s.done
	}
	options.ForwardID, options.Port = busy.ID, target
	if _, err := w.openSession(ctx, options, false, func(i sessionInfo) { t.Cleanup(func() { closeSession(i.ID) }) }); err == nil || !strings.Contains(err.Error(), "start port forward") {
		t.Fatalf("dialed despite occupied forward port: %v", err)
	}
	options.ForwardID, options.Port = rule.ID, port
	var forward sessionInfo
	info, err := w.openSession(ctx, options, false, func(i sessionInfo) { forward = i })
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession(forward.ID)
	defer closeSession(info.ID)
	if state, _, id := w.forwardStatus(rule.ID); state != forwardRunning || id != forward.ID {
		t.Fatalf("forward %q: %s", id, state)
	}
	options.Port = tn3270Listener(t)
	second, err := w.openSession(ctx, options, false, func(sessionInfo) { t.Error("started forward twice") })
	if err != nil {
		t.Fatal(err)
	}
	defer closeSession(second.ID)
}

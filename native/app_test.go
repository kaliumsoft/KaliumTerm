package native

import (
	"context"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestTitleBarPreservesInputFocus(t *testing.T) {
	frame := newWindowFrame(nil)
	command := ui.NewSignal("")
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			frame.titleBar(func() { ui.Spacer() })
			ui.TextInput(command).Label("Command").Focus()
		})
	}, 600, 300)
	t.Cleanup(tt.Close)

	tt.SetFocused(false)
	tt.SetFocused(true)
	tt.ClickAt(ui.Point{X: 300, Y: 20})
	if tt.WindowDrags() != 1 {
		t.Fatal("click did not reach the title-bar drag handle")
	}
	if !tt.Focused("Command") {
		t.Fatal("title-bar click dropped input focus")
	}
}

func TestPFKeySequence(t *testing.T) {
	for key, want := range map[int]string{
		1: "\x1bOP", 4: "\x1bOS", 5: "\x1b[15~", 12: "\x1b[24~",
		13: "\x1b[1;2P", 16: "\x1b[1;2S", 17: "\x1b[15;2~", 24: "\x1b[24;2~",
	} {
		if got := pfKeySequence(key); got != want {
			t.Errorf("PF%d sequence = %q, want %q", key, got, want)
		}
	}
	if got := pfKeySequence(25); got != "" {
		t.Errorf("invalid PF sequence = %q, want empty", got)
	}
}

func Test3270PanelVisible(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("no terminal library: %v", err)
	}
	for _, test := range []struct {
		width float32
		saved bool
	}{{1100, false}, {1100, true}, {640, true}, {400, true}} {
		t.Run(fmt.Sprintf("%g/saved=%t", test.width, test.saved), func(t *testing.T) {
			width := test.width
			store, err := storage.OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			port := tn3270Listener(t)
			if err := store.Update(func(data *storage.Data) error {
				data.Hosts = append(data.Hosts, storage.Host{ID: "mainframe", Label: "Mainframe", Protocol: storage.Protocol3270, Address: "127.0.0.1", Port: port})
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
			request := sessionOptions{Protocol: storage.Protocol3270, Address: "127.0.0.1", Port: port}
			if test.saved {
				request = sessionOptions{HostID: "mainframe"}
			}
			info, err := w.createSession(request)
			if err != nil {
				t.Fatal(err)
			}
			sess := w.lookup(info.ID)
			t.Cleanup(func() {
				_ = w.closeSession(info.ID)
				<-sess.done
			})
			a := newNativeApp(w, nil)
			tt := ui.NewTester(a.view, width, 600)
			t.Cleanup(tt.Close)
			a.update(func() {
				a.registerWithSettings(sess.info, nil)
				a.show(sess.info.ID)
			})
			t.Cleanup(func() { _ = a.tab(sess.info.ID).term.Close() })
			for range 3 {
				tt.Frame()
			}
			area, ok := tt.Find("Session output")
			if !ok || area.H < 50 {
				t.Fatalf("terminal bounds: %+v", area)
			}
			pad, ok := tt.Find("3270 keypad")
			if !ok || pad.H != 160 || pad.Y < area.Y+area.H || pad.Y+pad.H > 600 {
				t.Fatalf("keypad bounds %+v overlap terminal %+v or leave window", pad, area)
			}
			for _, name := range []string{"Program function 1", "Program function 24", "Program attention 3"} {
				if width < 800 && name != "Program function 1" {
					tt.Scroll(pad.Center(), 2000, 0)
					tt.Frame()
				}
				button, ok := tt.AccessByRole(ui.RoleButton, name)
				if !ok || button.Bounds.H < 20 || button.Bounds.Y < area.Y+area.H || button.Bounds.Y+button.Bounds.H > 600 {
					t.Errorf("%s bounds %+v overlap terminal %+v or leave window", name, button.Bounds, area)
				}
			}
			if width == 1100 && os.Getenv("KALIUMTERM_SHOT") != "" {
				file, err := os.Create(filepath.Join(os.Getenv("KALIUMTERM_SHOT"), "3270-keypad.png"))
				if err != nil {
					t.Fatal(err)
				}
				defer file.Close()
				if err := png.Encode(file, tt.Image()); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestSSHConnectingScreen(t *testing.T) {
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 640, 420)
	defer tt.Close()
	sess := &session{
		info: sessionInfo{ID: "connecting", Title: "dev.example.test", Interactive: true},
		done: make(chan struct{}), firstOutput: make(chan struct{}),
	}
	defer close(sess.done)
	w.sessions[sess.info.ID] = sess
	a.update(func() {
		a.registerWithSettings(sess.info, nil)
		a.show(sess.info.ID)
	})
	tt.Frame()
	tt.SetDark(true)
	if _, ok := tt.AccessByRole(ui.RoleProgress, "Connection progress"); !ok || !tt.HasText("Connecting…") ||
		!tt.HasText("dev.example.test") || !tt.HasText("Cancel connection") || !tt.HasText("Show terminal") {
		t.Fatalf("connecting screen: %q", tt.Texts())
	}
	_, _ = sess.Write([]byte("\x1b[?25h\r\n"))
	tt.Frame()
	if !tt.HasText("Connecting…") {
		t.Fatal("terminal setup bytes dismissed the connecting screen")
	}
	_, _ = sess.Write([]byte("me@dev.example.test's password: "))
	waitFor(t, tt, "the terminal", func() bool { return tt.HasText("The terminal is unavailable.") })
	if tt.HasText("Connecting…") {
		t.Fatal("connecting screen hid the authentication prompt")
	}
}

func TestRenameTab(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	tt.SetSystemMenus(true)
	a.update(func() {
		for _, id := range []string{"first", "second"} {
			info := sessionInfo{ID: id, Title: id, Interactive: true}
			w.sessions[id] = &session{info: info}
			a.registerWithSettings(info, nil)
		}
		a.show("second")
	})
	tt.Frame()
	rename := func(title, next string) {
		t.Helper()
		if err := tt.RightClick(title); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("Rename tab…"); err != nil {
			t.Fatal(err)
		}
		tt.Type(next)
	}
	rename("first", "  Déploiement  ")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("Close Déploiement") || !tt.HasText("Close second") || w.lookup("first").info.Title != "first" {
		t.Fatalf("rename changed the wrong title: %q", tt.Texts())
	}
	rename("Déploiement", "discard")
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	rename("Déploiement", "   ")
	if err := tt.Click("Rename"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Close first") {
		t.Fatalf("blank name did not restore original title: %q", tt.Texts())
	}

	center := func(label string) ui.Point {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q: %q", label, tt.Texts())
		}
		return ui.Point{X: r.X + r.W/2, Y: r.Y + r.H/2}
	}
	tt.ClickCount(center("first"), 1)
	if a.renaming.Peek() != nil || a.active.Peek() != "first" {
		t.Fatal("a single click must only show the tab")
	}
	tt.ClickCount(center("first"), 2)
	tt.Type("twice")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if !tt.HasText("Close twice") {
		t.Fatalf("double click did not rename: %q", tt.Texts())
	}
	tt.ClickCount(center("Close twice"), 2)
	if a.renaming.Peek() != nil {
		t.Fatal("double click on the close button opened the rename dialog")
	}
}

func TestTitleBarDoubleClickRunsAction(t *testing.T) {
	frame := newWindowFrame(nil)
	doubles := 0
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			frame.titleBar(func() { ui.Spacer() }, func() { doubles++ })
		})
	}, 600, 300)
	t.Cleanup(tt.Close)

	tt.ClickCount(ui.Point{X: 300, Y: 20}, 2)
	if doubles != 1 || tt.TitleBarDoubleClicks() != 0 {
		t.Fatalf("double click ran the action %d times, and maximized %d times", doubles, tt.TitleBarDoubleClicks())
	}
}

func TestLibraryFeatureNavigation(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
	a := newNativeApp(w, nil)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	if err := tt.Click("Library"); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"Hosts", "Identities", "Keys", "Snippets", "Port forwarding", "Known hosts", "Session logs", "Settings", "Import"} {
		if !tt.HasText(text) {
			t.Errorf("library lacks %q: %q", text, tt.Texts())
		}
	}
	if dir := os.Getenv("KALIUMTERM_SHOT"); dir != "" {
		save := func(name string) {
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			if err := png.Encode(f, tt.Image()); err != nil {
				f.Close()
				t.Fatal(err)
			}
			if err := f.Close(); err != nil {
				t.Fatal(err)
			}
		}
		save("library-empty.png")
		a.update(func() {
			a.data.Set(storage.Data{Hosts: []storage.Host{
				{ID: "one", Label: "Web server", Address: "web.example.com", Protocol: storage.ProtocolSSH, Username: "deploy", Group: "Production"},
				{ID: "two", Label: "Build server", Address: "build.example.com", Protocol: storage.ProtocolSSH, Username: "ci", Group: "Development"},
				{ID: "three", Label: "Switch console", Address: "/dev/ttyUSB0", Protocol: "Serial", Group: "Lab"},
				{ID: "four", Label: "Local shell", Protocol: "Local"},
			}})
		})
		tt.Frame()
		save("library-redesign.png")
	}
}

func TestLibraryDirectKeyImport(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), store: store}, nil)
	a.library.open.Set(true)
	a.library.collection.Set("Keys")
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	if err := tt.Click("Import SSH key"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Private or public key") || !tt.HasText("Open file…") {
		t.Fatalf("missing import controls: %q", tt.Texts())
	}
}

func TestNativeViewSmoke(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	loadErr := terminal.Load()
	if loadErr != nil {
		t.Logf("terminal library unavailable, the panes show no terminal: %v", loadErr)
	}
	a := newNativeApp(w, loadErr)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v (texts %q)", label, err, tt.Texts())
		}
	}
	for _, text := range []string{"Menu", "Library", "SFTP", "New connection", "Open a session"} {
		if !tt.HasText(text) {
			t.Fatalf("main view lacks %q: %q", text, tt.Texts())
		}
	}

	click("Menu")
	if err := tt.ChooseMenuItem("About KaliumTerm"); err != nil {
		t.Fatal(err)
	}
	if !tt.HasText("Version " + appVersion) {
		t.Fatal("About dialog did not show the build version")
	}
	click("OK")

	// The connect dialog.
	click("New connection")
	if !a.library.open.Peek() || a.library.collection.Peek() != "Hosts" {
		t.Fatal("expected Hosts library")
	}
	click("Quick connect…")
	for _, text := range []string{"Protocol", "Host or SSH config alias", "Uses your OpenSSH keys, agent and known hosts."} {
		if !tt.HasText(text) {
			t.Fatalf("connect dialog lacks %q: %q", text, tt.Texts())
		}
	}
	click("Connect")
	if !tt.HasText("Enter an SSH host or config alias") {
		t.Fatalf("empty host not reported: %q", tt.Texts())
	}
	click("Cancel")
	if a.connect.open.Peek() {
		t.Fatal("connect dialog stayed open")
	}

	// The SFTP chip opens the SFTP host picker; the + button offers SSH through the library.
	click("SFTP")
	if !a.sftp.open.Peek() || a.connect.open.Peek() {
		t.Fatalf("SFTP chip: picker open %v, connect open %v", a.sftp.open.Peek(), a.connect.open.Peek())
	}
	click("Close SFTP")
	click("New connection")
	if !a.library.open.Peek() || a.library.collection.Peek() != "Hosts" {
		t.Fatal("expected Hosts library")
	}
	click("Quick connect…")
	if a.connect.protocol.Peek() != "SSH" {
		t.Fatalf("new connection protocol %q", a.connect.protocol.Peek())
	}
	click("Cancel")

	// The library, its editor, and a saved host.
	click("Library")
	if !tt.HasText("Import connections…") || !tt.HasText("Hosts") || !tt.HasText("Port forwarding") ||
		!tt.HasText("Identities") || !tt.HasText("Import") {
		t.Fatalf("library: %q", tt.Texts())
	}
	click("Import")
	if !tt.HasText("Import SSH config") || !tt.HasText("Import PuTTY sessions") || !tt.HasText("Import Termius data") {
		t.Fatalf("library imports: %q", tt.Texts())
	}
	click("Hosts")
	click("Add host")
	if !tt.HasText("Jump host") || !tt.HasText("Skip close confirmation") {
		t.Fatalf("host editor: %q", tt.Texts())
	}
	click("Address")
	tt.Type("box.test")
	click("Save")
	waitFor(t, tt, "the host saved", func() bool { return len(store.Snapshot().Hosts) == 1 && a.editing.Peek() == nil })
	if hosts := store.Snapshot().Hosts; len(hosts) != 1 || hosts[0].Address != "box.test" || hosts[0].Port != 22 || hosts[0].Protocol != storage.ProtocolSSH {
		t.Fatalf("saved hosts %+v (texts %q)", hosts, tt.Texts())
	}
	// The host menu keeps all actions available.
	tt.SetSystemMenus(true)
	click("Options for box.test")
	if menu := strings.Join(tt.Menu(), ","); !strings.HasPrefix(menu, "Connect,SFTP,Verify keys,Password,Edit,Delete,-,Icon") {
		t.Fatalf("host card menu: %s", menu)
	}
	if err := tt.ChooseMenuItem("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.SetSystemMenus(false)
	click("Delete")
	waitFor(t, tt, "the host to be deleted", func() bool { return len(a.data.Peek().Hosts) == 0 })
	if hosts := store.Snapshot().Hosts; len(hosts) != 0 {
		t.Fatalf("host not deleted: %+v", hosts)
	}
	click("Close library")

	// A local shell's tab, whose close button asks while it runs.
	info, err := w.createSession(sessionOptions{})
	if err != nil {
		t.Fatal(err)
	}
	a.update(func() {
		a.registerWithSettings(info, nil)
		a.show(info.ID)
	})
	tt.Frame()
	tt.Frame()
	if !tt.HasText("Running") || !tt.HasText("Close Local shell") {
		t.Fatalf("session pane: %q", tt.Texts())
	}
	if loadErr == nil && info.Interactive {
		tab := a.tab(info.ID)
		deadline := time.Now().Add(20 * time.Second)
		typed := false
		for strings.Count(tab.term.Text(), "native-hello") < 2 {
			if !typed && strings.TrimSpace(tab.term.Text()) != "" {
				tt.Type("echo native-hello")
				tt.Key(0, ui.KeyEnter)
				typed = true
			}
			if time.Now().After(deadline) {
				t.Fatalf("terminal shows %q", tab.term.Text())
			}
			time.Sleep(20 * time.Millisecond)
			tt.Frame()
		}
	}
	if tab := a.tab(info.ID); tab.term != nil {
		t.Logf("interactive %v; terminal shows %q", info.Interactive, strings.TrimSpace(tab.term.Text()))
		// A setting only a new terminal takes remakes it, showing the same.
		before := tab.term
		settings := store.Snapshot().Settings
		settings.Cursor, settings.FontSize = "Bar", 18
		raw, _ := json.Marshal(settings)
		data, err := w.saveCollection("settings", raw)
		if err != nil {
			t.Fatal(err)
		}
		a.update(func() { a.data.Set(data) })
		waitFor(t, tt, "the terminal made again", func() bool { return tab.term != before })
		if tab.term == before || tab.prefs.Cursor != "Bar" || !strings.Contains(tab.term.Text(), "native-hello") {
			t.Fatalf("settings not applied: remade %v, prefs %+v, text %q", tab.term != before, tab.prefs, tab.term.Text())
		}
	}
	// The tab's menu moves the session to a window of its own and holds the
	// layout choices.
	tt.SetSystemMenus(true)
	if err := tt.RightClick("Local shell"); err != nil {
		t.Fatal(err)
	}
	wantMenu := "Rename tab…,Session settings…,Receive keystrokes,Duplicate session,Duplicate in new window,-,Move to new window,-,Layout,-,Close"
	if tab := a.tab(info.ID); tab.term != nil {
		wantMenu = "Copy,Paste,Select All,-,Find in terminal,Reset terminal,-," + wantMenu
	}
	if menu := strings.Join(tt.Menu(), ","); menu != wantMenu {
		t.Fatalf("tab menu: %s", menu)
	}
	for _, newWindow := range []bool{false, true} {
		label, in := "Duplicate session", a
		if newWindow {
			label = "Duplicate in new window"
		}
		if err := tt.ChooseMenuItem(label); err != nil {
			t.Fatal(err)
		}
		if newWindow {
			in = a.group.windows[1]
			other := ui.NewTester(in.view, 1100, 700)
			t.Cleanup(other.Close)
			waitFor(t, other, label, func() bool { tt.Frame(); return len(in.tabs.Peek()) == 1 })
			if !other.HasText("Library") || !other.HasText("New connection") {
				t.Fatalf("the new window is not a full one: %q", other.Texts())
			}
		} else {
			waitFor(t, tt, label, func() bool { return len(a.tabs.Peek()) == 2 })
		}
		original, duplicate := a.tabs.Peek()[0], in.tabs.Peek()[len(in.tabs.Peek())-1]
		if original.id != info.ID || original.closed.Peek() || duplicate.id == info.ID || in.active.Peek() != duplicate.id {
			t.Fatalf("%s did not open an independent session in the expected place", label)
		}
		if newWindow && len(a.tabs.Peek()) != 1 {
			t.Fatal("the duplicate appeared in the first window")
		}
		a.update(func() { in.closeTab(duplicate) })
		tt.Frame()
		if err := tt.RightClick("Local shell"); err != nil {
			t.Fatal(err)
		}
	}
	if term := a.tab(info.ID).term; term != nil {
		term.Feed([]byte("\r\nfind-dialog-marker 729\r\n"))
		if err := tt.ChooseMenuItem("Reset terminal"); err != nil {
			t.Fatal(err)
		}
		if err := tt.RightClick("Local shell"); err != nil {
			t.Fatal(err)
		}
		if err := tt.ChooseMenuItem("Find in terminal"); err != nil {
			t.Fatal(err)
		}
		click("Regular expression")
		click("Search terminal buffer")
		tt.Type("find-dialog-marker [0-9]+")
		tt.Key(0, ui.KeyEnter)
		tt.Frame()
		if !tt.HasText("1 match.") {
			t.Fatalf("terminal search results: %q", tt.Texts())
		}
		click("Close")
		if err := tt.RightClick("Local shell"); err != nil {
			t.Fatal(err)
		}
	}
	if err := tt.ChooseMenuItem("Layout", "Show one pane"); err != nil {
		t.Fatal(err)
	}
	tt.SetSystemMenus(false)
	tt.Frame()
	click("Close Local shell")
	if a.closing.Peek() == nil || !tt.HasText("Don't ask again") {
		t.Fatalf("close asked nothing: %q", tt.Texts())
	}
	click("Cancel")
	if w.lookup(info.ID) == nil || len(a.tabs.Peek()) != 1 {
		t.Fatal("cancel closed the session")
	}
	click("Close Local shell")
	click("Don't ask again")
	click("Confirm close")
	if w.lookup(info.ID) != nil || len(a.tabs.Peek()) != 0 {
		t.Fatal("confirmed close left the session")
	}
	if !store.Snapshot().Settings.SkipCloseConfirm {
		t.Fatal("don't ask again was not saved in the settings")
	}
	if !tt.HasText("Open a session") {
		t.Fatalf("empty workspace: %q", tt.Texts())
	}
	// A Reconnect that fails can be tried again.
	broken := &session{info: sessionInfo{ID: "broken-session", Title: "Broken"}, closed: true, cancel: func() {},
		reconnect: sessionOptions{Destination: "-oProxyCommand=x"}, done: make(chan struct{})}
	close(broken.done)
	w.mu.Lock()
	w.sessions[broken.info.ID] = broken
	w.mu.Unlock()
	a.update(func() {
		a.registerWithSettings(broken.info, nil)
		a.show(broken.info.ID)
	})
	waitFor(t, tt, "the exited pane", func() bool { return tt.HasText("Session ended") })
	if !tt.HasText("Closing in") {
		t.Fatal("ended session has no auto-close countdown")
	}
	click("Keep Open")
	if tt.HasText("Closing in") || a.tab(broken.info.ID) == nil {
		t.Fatal("cancel did not keep the ended session open")
	}
	click("Reconnect")
	waitFor(t, tt, "the reconnect error", func() bool { return a.notice.Peek() != "" })
	if info, ok := tt.AccessByRole(ui.RoleButton, "Reconnect"); !ok || info.Disabled {
		t.Fatalf("Reconnect after a failure: %+v, %v", info, ok)
	}
	click("Close now")
	if a.tab(broken.info.ID) != nil {
		t.Fatal("Close now left the ended session open")
	}
	// A connection refused for an unknown host key asks to save it. The
	// scan is a stub, and the reconnect fails validation, so nothing
	// connects anywhere.
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	a.scanKeys = func(_ context.Context, problem hostKeyProblem, _ sessionOptions) ([]scannedHostKey, error) {
		return []scannedHostKey{{storage.KnownHost{Host: problem.Host, Port: problem.Port, Key: key}, "SHA256:stub-fingerprint"}}, nil
	}
	resolved := make(chan []string, 8)
	a.resolveSSHTargets = func(_ context.Context, probe []string) []hostPort {
		resolved <- probe
		return []hostPort{{"192.0.2.7", 22}}
	}
	refusedOutput := "No ED25519 host key is known for 192.0.2.7 and you have requested strict checking.\r\nHost key verification failed.\r\n"
	endSession := func(id string, probe []string, output string) *session {
		s := &session{info: sessionInfo{ID: id, Title: "Refused", Interactive: true}, cancel: func() {},
			reconnect: sessionOptions{Destination: "-oProxyCommand=x"}, done: make(chan struct{}),
			sshProbe: probe, output: []byte(output)}
		w.mu.Lock()
		w.sessions[id] = s
		w.mu.Unlock()
		a.update(func() {
			a.registerWithSettings(s.info, nil)
			a.show(id)
		})
		tt.Frame()
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		close(s.done)
		return s
	}
	probe := []string{"-G", "--", "example-alias"}
	refused := func(id string) *session { return endSession(id, probe, refusedOutput) }
	// Output a remote side printed cannot ask to trust another host, and
	// only SSH sessions ask at all.
	endSession("spoofed", probe, "No ED25519 host key is known for 203.0.113.9 and you have requested strict checking.\r\nHost key verification failed.\r\n")
	waitFor(t, tt, "the spoofed session checked", func() bool { return len(resolved) == 1 })
	<-resolved
	endSession("telnet", nil, refusedOutput)
	for range 10 {
		tt.Frame()
	}
	if a.hostKey.Peek() != nil || len(resolved) != 0 {
		t.Fatal("a host key question for output the session's own ssh did not print")
	}
	refused("refused-1")
	waitFor(t, tt, "the host key question", func() bool { return tt.HasText("SHA256:stub-fingerprint") })
	if !tt.HasText("Unknown host key for 192.0.2.7") || tt.HasText("Replace and connect") {
		t.Fatalf("host key question: %q", tt.Texts())
	}
	click("Don't connect")
	if a.hostKey.Peek() != nil || len(store.Snapshot().KnownHosts) != 0 {
		t.Fatal("declining saved a key")
	}
	refused("refused-2")
	waitFor(t, tt, "the host key question again", func() bool { return tt.HasText("SHA256:stub-fingerprint") })
	click("Save and connect")
	waitFor(t, tt, "the key saved", func() bool { return len(store.Snapshot().KnownHosts) == 1 && a.hostKey.Peek() == nil })
	if got := store.Snapshot().KnownHosts[0]; got != (storage.KnownHost{Host: "192.0.2.7", Port: 22, Key: key}) {
		t.Fatalf("saved %+v", got)
	}
	// With a key saved, the question offers to replace it.
	refused("refused-3")
	waitFor(t, tt, "the replace offer", func() bool { return tt.HasText("Replace and connect") })
	click("Don't connect")

	if u := tt.Untracked(); len(u) > 0 {
		t.Errorf("untracked reads: %v", u)
	}
}

// waitFor runs frames until done reports true, as posted work finishes.
func waitFor(t *testing.T, tt *ui.Tester, what string, done func() bool) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for !done() {
		if time.Now().After(deadline) {
			t.Fatalf("waiting for %s: %q", what, tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
		tt.Frame()
	}
}

// With copy on select, a secondary click only pastes: the selection is
// already copied. Without it, the click copies a selection or pastes.
func TestTerminalRightClick(t *testing.T) {
	cases := []struct {
		paste, copyOnSelect bool
		want                terminal.RightClickAction
	}{
		{true, true, terminal.RightClickPaste},
		{true, false, terminal.RightClickCopyOrPaste},
		{false, true, terminal.RightClickContextMenu},
	}
	for _, c := range cases {
		prefs := terminalPrefs{RightClickPaste: c.paste, CopyOnSelect: c.copyOnSelect}
		if got := prefs.options(nil).RightClick; got != c.want {
			t.Errorf("paste %v, copy on select %v: right click %v, want %v", c.paste, c.copyOnSelect, got, c.want)
		}
	}
	// Turning copy on select on or off changes the click, which only a new terminal takes.
	if (terminalPrefs{RightClickPaste: true}).madeWith(terminalPrefs{RightClickPaste: true, CopyOnSelect: true}) {
		t.Error("copy on select change kept the terminal")
	}
	if (terminalPrefs{}).madeWith(terminalPrefs{ClipboardWrite: true}) {
		t.Error("clipboard write change kept the terminal")
	}
	if storage.DefaultSettings().ClipboardWrite || !(terminalPrefs{}).options(nil).NoClipboardWrite {
		t.Error("programs should not write the clipboard by default")
	}
	if !storage.DefaultSettings().CopyOnSelect || !storage.DefaultSettings().RightClickPaste {
		t.Error("new libraries should copy on select and paste on right click")
	}
}

func TestLibraryKnownHostsByValue(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	if _, err := w.saveCollection("known_hosts", []byte(`[{"host":"a.test","port":22,"key":"ssh-ed25519 A"},{"host":"b.test","port":22,"key":"ssh-ed25519 B"}]`)); err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(w, errNoTerminal)
	a.data.Set(w.snapshot())
	action := func(r record, label string) func() error {
		for _, act := range a.recordActions("known_hosts", r, text(r["host"]), "") {
			if act.label == label {
				return act.run
			}
		}
		t.Fatalf("no %s action", label)
		return nil
	}
	shown := records(w.snapshot(), "known_hosts")
	// B is opened for editing and A deleted while the views are stale.
	if err := action(shown[1], "Edit")(); err != nil {
		t.Fatal(err)
	}
	editor := a.editing.Peek()
	if err := action(shown[0], "Delete")(); err != nil {
		t.Fatal(err)
	}
	a.confirming.Peek().onOK()
	// A key added meanwhile survives.
	if err := store.Update(func(data *storage.Data) error {
		data.KnownHosts = append(data.KnownHosts, storage.KnownHost{Host: "c.test", Port: 22, Key: "ssh-ed25519 C"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	edited := record{"host": "b.test", "port": float64(2222), "key": "ssh-ed25519 B"}
	if _, err := editor.submit(edited); err != nil {
		t.Fatal(err)
	}
	got := store.Snapshot().KnownHosts
	if len(got) != 2 || got[0].Host != "b.test" || got[0].Port != 2222 || got[1].Host != "c.test" {
		t.Fatalf("known hosts %+v", got)
	}
}

// A PuTTY key that cannot be read does not hide the hosts that were imported.
func TestPuttyImportShowsHostsWithBadKey(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("PuTTY sessions are in the registry")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".putty", "sessions")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	saved := "HostName=web.example\nProtocol=ssh\nPortNumber=22\nPublicKeyFile=/missing.ppk\n"
	if err := os.WriteFile(filepath.Join(dir, "web"), []byte(saved), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}, errNoTerminal)
	a.library.collection.Set(collectionByKey("imports").title)
	a.library.open.Set(true)
	tt := ui.NewTester(a.view, 1000, 700)
	defer tt.Close()
	if err := tt.Click("Import PuTTY sessions"); err != nil {
		t.Fatal(err)
	}
	if hosts := a.data.Peek().Hosts; len(hosts) != 1 {
		t.Fatalf("shown hosts: %v", hosts)
	}
	if message := a.library.message.Peek(); !strings.Contains(message, "key was skipped") {
		t.Fatalf("message: %q", message)
	}
}

func TestChangedHostKeyReconnect(t *testing.T) {
	for _, engine := range []string{"builtin", "openssh"} {
		t.Run(engine, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", "password")
			host := server.saved("box")
			if engine == "builtin" {
				host.SSHEngine = engine
			}
			old := server.known()
			old.Key = startSSHServer(t, server.host, "password").key
			w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{
				Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{old},
			})
			a := newNativeApp(w, errNoTerminal)
			tt := ui.NewTester(a.view, 1100, 700)
			defer tt.Close()
			sess, output := openTestSession(t, w, host.ID)
			ended(t, sess, output)

			var tab *tab
			a.update(func() {
				tab = a.registerWithSettings(sess.info, nil)
				a.show(tab.id)
			})
			tt.Frame()
			waitFor(t, tt, "changed key", func() bool { return tt.HasText("Replace and connect") })
			if err := tt.Click("Don't connect"); err != nil {
				t.Fatal(err)
			}
			tt.Frame()
			if got := w.snapshot().KnownHosts; len(got) != 1 || got[0] != old || tab.s != sess {
				t.Fatal("declining changed trust or reconnected")
			}
			if err := tt.Click("Review host key"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, tt, "replacement", func() bool {
				button, ok := tt.AccessByRole(ui.RoleButton, "Replace and connect")
				return ok && !button.Disabled
			})
			for _, key := range []string{old.Key, server.key} {
				fingerprint := parseHostKeys(host.Address, host.Port, host.Address+" "+key)[0].Fingerprint
				if !strings.Contains(strings.Join(tt.Texts(), " "), fingerprint) {
					t.Fatalf("missing %s: %q", fingerprint, tt.Texts())
				}
			}
			if err := tt.Click("Replace and connect"); err != nil {
				t.Fatal(err)
			}
			waitFor(t, tt, "reconnected shell", func() bool {
				_, ok := tab.s.loggedIn()
				return tab.s != sess && ok
			})
			tab.s.cancel()
			<-tab.s.done
			if got := w.snapshot().KnownHosts; len(got) != 1 || got[0] != server.known() {
				t.Fatalf("saved keys: %+v", got)
			}
		})
	}
}

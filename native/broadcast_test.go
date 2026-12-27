package native

import (
	"context"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestTyped(t *testing.T) {
	for p, want := range map[string]bool{
		// Keys, text and pastes.
		"a": true, "hello world": true, "héllo €": true, "\r": true, "\x03": true, "\x07": true, "\x7f": true,
		"\x1b": true, "\x1b\x1b": true, "\x1bb": true, "\x1bé": true, "\x1b\r": true, "\x1b]": true, "\x1bP": true, "\x1b[": true,
		"\x1b[A": true, "\x1b[1;5C": true, "\x1bOA": true, "\x1bOP": true, "\x1b\x1b[A": true, "\x1b[3~": true, "\x1b[15;2~": true,
		"\x1b[Z": true, "\x1b[H": true, "\x1b[97;5u": true, "\x1b[97;1:3u": true, "\x1b[27;5;13~": true,
		"\x1b[65;30;97;1;0;1_": true, "\x1b[200~ls\n\x1b[201~": true, "\x1b[200~\x1b[201~": true, "one\ntwo": true,
		// What the terminal sends by itself.
		"": false, "\x1b[24;80R": false, "\x1b[?24;80;1R": false, "\x1b[1;2R": false, "\x1b[?62;22c": false, "\x1b[>1;10;0c": false,
		"\x1b[0n": false, "\x1b[?2004;1$y": false, "\x1b[4;2$y": false, "\x1b[?997;1n": false, "\x1b[?1u": false,
		"\x1b[8;24;80t": false, "\x1b[48;24;80;400;800t": false, "\x1b[>4;2m": false, "\x1b]10;rgb:ffff/ffff/ffff\x1b\\": false,
		"\x1b]52;c;aGk=\x07": false, "\x1bP>|ghostty 1.0\x1b\\": false, "\x1b_Gi=1;OK\x1b\\": false, "\x1b[I": false, "\x1b[O": false,
		"\x1b[<0;10;5M": false, "\x1b[<0;10;5m": false, "\x1b[M !!": false, "\x1b[32;10;5M": false,
		"aGVsbG8=\x1b\\\x1b]5522;type=read:status=DONE\x1b\\": false,
	} {
		if typed([]byte(p)) != want {
			t.Errorf("typed(%q) = %v, want %v", p, !want, want)
		}
	}
}

// keysApp is a window of sessions whose input is recorded, each with its
// terminal's connection.
func keysApp(t *testing.T, names ...string) (*nativeApp, map[string]*fakeInput, map[string]*sessionConn) {
	t.Helper()
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	inputs, conns := map[string]*fakeInput{}, map[string]*sessionConn{}
	for _, id := range names {
		info := sessionInfo{ID: id, Title: id, Interactive: true, Latin1: id == "latin"}
		inputs[id] = &fakeInput{}
		w.sessions[id] = &session{info: info, input: inputs[id], cancel: func() {}}
		a.registerWithSettings(info, nil)
		conns[id] = w.sessions[id].attach()
	}
	t.Cleanup(func() { a.group.checkAll(false) })
	return a, inputs, conns
}

func check(a *nativeApp, ids ...string) {
	for _, t := range a.group.tabs() {
		for _, id := range ids {
			if t.id == id {
				t.receiving.Set(true)
			}
		}
	}
	a.group.shareKeys()
}

func typeIn(t *testing.T, c *sessionConn, text string) {
	t.Helper()
	if n, err := c.Write([]byte(text)); err != nil || n != len(text) {
		t.Fatalf("write %q: %d, %v", text, n, err)
	}
}

// received reads what a session is sent; it waits for the target's goroutine.
func received(t *testing.T, f *fakeInput, want string) {
	t.Helper()
	tt := ui.NewTester(func() {}, 100, 100)
	defer tt.Close()
	waitFor(t, tt, "input "+want, func() bool { return len(f.String()) >= len(want) })
	if got := f.String(); got != want {
		t.Fatalf("received %q, want %q", got, want)
	}
}

func TestKeysGoToCheckedSessions(t *testing.T) {
	a, in, conn := keysApp(t, "one", "two", "latin", "other")
	pipe := sessionInfo{ID: "pipe", Title: "pipe"}
	piped := &fakeInput{}
	a.w.sessions["pipe"] = &session{info: pipe, input: piped, cancel: func() {}}
	a.registerWithSettings(pipe, nil)

	check(a, "one")
	if a.w.sessions["one"].peers.Load() != nil {
		t.Fatal("a single checked session sends keys")
	}
	check(a, "two", "latin", "pipe")
	if got := a.group.receivers.Peek(); got != 3 {
		t.Fatalf("%d receivers, want 3", got)
	}
	typeIn(t, conn["one"], "é")
	typeIn(t, conn["one"], "\x1b[24;80R") // a reply stays where it was asked
	typeIn(t, conn["one"], "x")
	typeIn(t, conn["other"], "alone")
	received(t, in["one"], "é\x1b[24;80Rx")
	received(t, in["two"], "éx")
	received(t, in["latin"], "\xe9x")
	received(t, in["other"], "alone")
	if piped.String() != "" {
		t.Fatalf("a session without a terminal received %q", piped.String())
	}

	a.group.checkAll(true)
	if a.tab("pipe").receiving.Peek() || a.group.receivers.Peek() != 4 {
		t.Fatal("All must check the interactive sessions only")
	}
	a.group.checkAll(false)
	typeIn(t, conn["one"], "z")
	received(t, in["one"], "é\x1b[24;80Rxz")
	received(t, in["two"], "éx")
	if len(a.group.keys) != 0 {
		t.Fatal("None left targets running")
	}
}

// heldInput blocks every write until released.
type heldInput struct {
	fakeInput
	release chan struct{}
}

func (h *heldInput) Write(p []byte) (int, error) {
	<-h.release
	return h.fakeInput.Write(p)
}

func TestBlockedTargetIsDropped(t *testing.T) {
	a, in, conn := keysApp(t, "one", "two", "slow")
	held := &heldInput{release: make(chan struct{})}
	defer close(held.release)
	a.w.sessions["slow"].input = held
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() { check(a, "one", "two", "slow") })
	tt.Frame()
	// The blocked target holds one write and keyBacklog more. Waiting for the
	// other target keeps it from falling behind too.
	want := ""
	for range keyBacklog + 2 {
		typeIn(t, conn["one"], "k")
		want += "k"
		waitFor(t, tt, "the other target", func() bool { return len(in["two"].String()) >= len(want) })
	}
	received(t, in["one"], want)
	received(t, in["two"], want)
	waitFor(t, tt, "the blocked session to be dropped", func() bool { return !a.tab("slow").receiving.Peek() })
	if got := a.notice.Peek(); got != "slow fell behind and no longer receives keystrokes" {
		t.Fatalf("notice %q", got)
	}
	if a.group.receivers.Peek() != 2 {
		t.Fatal("the other sessions were unchecked")
	}
}

func TestKeysFollowTheTab(t *testing.T) {
	a, in, conn := keysApp(t, "one", "two", "three")
	check(a, "one", "two", "three")

	b := a.openWindow(nil)
	a.moveTab(a.tab("two"), b, nil)
	typeIn(t, conn["one"], "a")
	received(t, in["two"], "a")
	received(t, in["three"], "a")

	// A reconnect: the tab keeps its check for its new session.
	next := sessionInfo{ID: "again", Title: "one", Interactive: true}
	fresh := &fakeInput{}
	a.w.sessions["again"] = &session{info: next, input: fresh, cancel: func() {}}
	old := a.w.sessions["one"]
	one := a.tab("one")
	a.replaceSession(one, next)
	if old.peers.Load() != nil || !one.receiving.Peek() {
		t.Fatal("the check did not follow the new session")
	}
	typeIn(t, a.w.sessions["again"].attach(), "b")
	received(t, in["two"], "ab")
	typeIn(t, conn["three"], "c")
	received(t, fresh, "bc")
	received(t, in["two"], "abc")

	b.closeTab(b.tab("two"))
	typeIn(t, conn["three"], "d")
	received(t, fresh, "bcd")
	received(t, in["two"], "abc")
	if a.group.receivers.Peek() != 2 {
		t.Fatal("closing a tab did not drop its check")
	}
}

func TestSendKeystrokesDialog(t *testing.T) {
	a, in, conn := keysApp(t, "one", "two")
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() { a.show("one") })
	tt.Frame()
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	checked := func(n int) {
		t.Helper()
		if got := a.group.receivers.Peek(); got != n {
			t.Fatalf("%d checked, want %d", got, n)
		}
		if tt.HasText("Keystrokes go to") != (n >= 2) {
			t.Fatalf("strip shown is wrong with %d checked: %q", n, tt.Texts())
		}
	}
	click("Send keystrokes")
	click("All")
	checked(2)
	click("None")
	checked(0)
	// A box, which the tab of the same name precedes.
	box := func(name string) {
		t.Helper()
		for _, n := range tt.AccessAll() {
			if n.Name == name && n.Role == ui.RoleCheckBox {
				tt.ClickAt(ui.Point{X: n.Bounds.X + 5, Y: n.Bounds.Y + n.Bounds.H/2})
				tt.Frame()
				return
			}
		}
		t.Fatalf("no check box %q", name)
	}
	box("one")
	checked(1)
	box("two")
	checked(2)
	typeIn(t, conn["one"], "hi")
	received(t, in["two"], "hi")
	click("Done")
	checked(2)
	click("Stop")
	checked(0)
}

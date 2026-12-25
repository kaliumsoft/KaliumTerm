package native

import (
	"context"
	"image"
	"strings"
	"testing"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

func tabNames(a *nativeApp) string {
	var names []string
	for _, t := range a.tabs.Peek() {
		names = append(names, t.id)
	}
	return strings.Join(names, " ")
}

func TestMoveTabsBetweenWindows(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		for _, id := range []string{"one", "two", "three"} {
			info := sessionInfo{ID: id, Title: id, Interactive: true}
			w.sessions[id] = &session{info: info}
			a.registerWithSettings(info, nil)
		}
		a.show("one")
	})
	tt.Frame()
	drag := func(id string, to *nativeApp, at *tab, result transfer.Result) {
		t.Helper()
		for _, from := range a.group.windows {
			if moved := from.tab(id); moved != nil {
				(&draggedTab{t: moved, to: to, at: at}).finish(result)
				break
			}
		}
		tt.Frame()
	}
	want := func(app *nativeApp, names, active string) {
		t.Helper()
		if got := tabNames(app); got != names || app.active.Peek() != active {
			t.Fatalf("tabs %q, active %q; want %q, %q", got, app.active.Peek(), names, active)
		}
	}
	missed := transfer.Result{Canceled: true, Point: image.Pt(900, 500)}

	drag("three", a, a.tab("one"), transfer.Result{})
	want(a, "three one two", "one")

	drag("one", nil, nil, transfer.Result{Canceled: true, Escaped: true})
	if len(a.group.windows) != 1 {
		t.Fatal("a drag given up with Escape opened a window")
	}
	drag("one", nil, nil, missed)
	if len(a.group.windows) != 2 {
		t.Fatal("a tab dropped outside opened no window")
	}
	b := a.group.windows[1]
	want(a, "three two", "three")
	want(b, "one", "one")
	drag("one", nil, nil, missed)
	if len(a.group.windows) != 2 {
		t.Fatal("the only tab of a window went to yet another window")
	}

	drag("two", b, b.tab("one"), transfer.Result{})
	want(b, "two one", "two")
	drag("three", b, nil, transfer.Result{})
	want(b, "two one three", "three")
	if len(a.group.windows) != 1 || a.group.windows[0] != b || a.live() != b || a.group.focused != b {
		t.Fatal("the emptied first window did not close")
	}
	for _, id := range []string{"one", "two", "three"} {
		if w.lookup(id) == nil || b.tab(id).app != b {
			t.Fatalf("session %s was lost in the move", id)
		}
	}
}

func TestClosingWindowEndsOnlyItsSessions(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	b := a.openWindow(nil)
	for id, app := range map[string]*nativeApp{"one": a, "two": b} {
		info := sessionInfo{ID: id, Title: id, Interactive: true}
		w.sessions[id] = &session{info: info, cancel: func() {}}
		app.registerWithSettings(info, nil)
	}
	files := a.newFilesWindow(fileTarget{Destination: "me@box.test"}, "box")
	a.group.files = append(a.group.files, files)
	t.Cleanup(files.closed)
	if !a.closeBlocked() || a.confirming.Peek() == nil {
		t.Fatal("a window with running sessions closed without asking")
	}
	a.confirming.Peek().onOK()
	if w.lookup("one") != nil || w.lookup("two") == nil || files.a != b || len(a.group.windows) != 1 {
		t.Fatal("closing a window must end its sessions only, and keep SFTP windows")
	}
}

// Dragging a tab starts a system drag of it, which opens a window when it
// ends outside.
func TestDragTabInView(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		for _, id := range []string{"first", "second"} {
			info := sessionInfo{ID: id, Title: id, Interactive: true}
			w.sessions[id] = &session{info: info}
			a.registerWithSettings(info, nil)
		}
		a.show("first")
	})
	tt.Frame()
	from, _ := tt.Find("second")
	center := ui.Point{X: from.X + from.W/2, Y: from.Y + from.H/2}
	tt.Drag(center, ui.Point{X: center.X, Y: 400})
	if tt.DataDrag() == nil {
		t.Fatal("dragging a tab started no drag")
	}
	tt.FinishDataDrag(transfer.Result{Canceled: true, Point: image.Pt(900, 500)})
	tt.Frame()
	if len(a.group.windows) != 2 || tabNames(a) != "first" || tabNames(a.group.windows[1]) != "second" {
		t.Fatalf("%d windows, first with %q", len(a.group.windows), tabNames(a))
	}
}

// A session that ends after its tab moved shows so in the window it moved to.
func TestMovedTabFollowsItsSession(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	info := sessionInfo{ID: "one", Title: "one", Interactive: true}
	sess := &session{info: info, done: make(chan struct{})}
	w.sessions["one"] = sess
	a.registerWithSettings(info, nil)
	b := a.openWindow(nil)
	moved := a.tab("one")
	a.moveTab(moved, b, nil)
	tt.Frame()
	close(sess.done)
	waitFor(t, tt, "the moved tab to end", func() bool { return moved.closed.Peek() })
	if b.tab("one") != moved || moved.autoCloseTimer == nil {
		t.Fatal("the end of the session was not handled in the new window")
	}
	b.cancelAutoClose(moved)
}

func TestConfirmedCloseOfWindowNowLastAsksToQuit(t *testing.T) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	b := a.openWindow(nil)
	info := sessionInfo{ID: "one", Title: "one", Interactive: true}
	w.sessions["one"] = &session{info: info}
	a.registerWithSettings(info, nil)
	if !a.closeBlocked() {
		t.Fatal("closed without asking")
	}
	b.closeWindow()
	a.confirming.Peek().onOK()
	if a.closeOK || a.confirming.Peek().title != "Quit KaliumTerm?" {
		t.Fatal("the last window closed without the quit being confirmed")
	}
}

package native

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestSettingsWindow(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	a := newNativeApp(w, nil)
	// The main window, whose terminals take the settings, and the Settings
	// window beside it.
	main := ui.NewTester(a.view, 1100, 760)
	t.Cleanup(main.Close)
	tt := ui.NewTester(a.settingsView, 900, 680)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v (texts %q)", label, err, tt.Texts())
		}
	}
	// reach scrolls the page down to what a taller font puts below the fold,
	// and clicks it.
	reach := func(label string) {
		t.Helper()
		for range 30 {
			if tt.Click(label) == nil {
				return
			}
			tt.Scroll(ui.Point{X: 500, Y: 300}, 0, 100)
			tt.Frame()
		}
		click(label)
	}
	// settle waits for the settings save in flight and shows what it saved.
	settle := func() {
		t.Helper()
		deadline := time.Now().Add(10 * time.Second)
		for ch := a.group.settingsSaved; ch != nil; {
			select {
			case <-ch:
				ch = nil
			default:
				if time.Now().After(deadline) {
					t.Fatalf("the settings save did not finish")
				}
				time.Sleep(5 * time.Millisecond)
			}
		}
		tt.Frame()
		main.Frame()
	}
	saved := func() storage.Settings { t.Helper(); settle(); return store.Snapshot().Settings }

	a.openSettings()
	tt.Frame()
	for _, text := range []string{"Appearance", "Terminal", "Connections", "Serial", "Interface", "Terminal theme", "Font family", "Preview", "Dracula"} {
		if !tt.HasText(text) {
			t.Fatalf("settings lack %q: %q", text, tt.Texts())
		}
	}

	// A theme card is saved at once, and the open terminals take it.
	click("Dracula")
	tt.Frame()
	main.Frame()
	waitFor(t, tt, "the color scheme saved", func() bool { return saved().ColorScheme == "Dracula" })
	if got := saved().ColorScheme; got != "Dracula" {
		t.Fatalf("color scheme saved as %q", got)
	}
	waitFor(t, tt, "the terminals take it", func() bool {
		main.Frame()
		return a.prefs.Palette == "Dracula" && tt.Checked("Dracula")
	})
	if a.prefs.Palette != "Dracula" || !tt.Checked("Dracula") {
		t.Fatalf("terminals show %q; card checked %v", a.prefs.Palette, tt.Checked("Dracula"))
	}

	// The interface theme: light, then following the system.
	click("Light")
	tt.Frame()
	if s := saved(); !s.LightUI || s.UIFollowSystem {
		t.Fatalf("light: %+v", s)
	}
	click("Match system")
	tt.Frame()
	if s := saved(); s.LightUI || !s.UIFollowSystem {
		t.Fatalf("match system: %+v", s)
	}

	// Below the fold: scroll to it. A click on its name flips it, as on a label.
	reach("Ligatures")

	// Font size and line height step one at a time, within their bounds.
	click("Increase font size")
	tt.Frame()
	if s := saved(); s.FontSize != 15 || !tt.HasText("15 pt") {
		t.Fatalf("font size %v", s.FontSize)
	}
	click("Decrease font size")
	tt.Frame()
	if s := saved(); s.FontSize != 14 {
		t.Fatalf("font size %v", s.FontSize)
	}
	click("Decrease line height") // at 1.0 already: disabled
	for range 3 {
		click("Increase line height")
		tt.Frame()
	}
	if s := saved(); s.LineHeight != 1.3 || !tt.HasText("1.3×") {
		t.Fatalf("line height %v", s.LineHeight)
	}
	tt.Frame()
	if saved().Ligatures {
		t.Fatal("ligatures still on")
	}
	if f := a.prefs.font(); len(f.Features) == 0 {
		t.Fatalf("terminal font keeps ligatures: %+v", f)
	}

	// Another section.
	click("Terminal")
	tt.Frame()
	reach("Bar")
	tt.Frame()
	if got := saved().Cursor; got != "Bar" {
		t.Fatalf("cursor saved as %q", got)
	}
	reach("Blinking cursor")
	tt.Frame()
	if saved().CursorBlink {
		t.Fatal("cursor still blinks")
	}

	// Open links: a Ctrl+click opens a web link only while it is on.
	opens := func() bool {
		return !(&tab{prefs: a.prefs}).terminalOptions(a.prefs, nil).OpenLink("https://example.com")
	}
	if !opens() {
		t.Fatal("links do not open by default")
	}
	click("Terminal")
	tt.Frame()
	reach("Open links")
	tt.Frame()
	main.Frame()
	if saved().OpenLinks || opens() {
		t.Fatalf("links still open: saved %v", saved().OpenLinks)
	}

	click("Serial")
	tt.Frame()
	reach("Even")
	tt.Frame()
	if got := saved().Serial.Parity; got != "Even" {
		t.Fatalf("parity saved as %q", got)
	}

	session := &tab{title: ui.NewSignal("Test session"), override: ui.NewSignal[*storage.Settings](nil), prefs: a.prefs}
	a.openSettingsFor(session)
	tt.Frame()
	if tt.HasText("Serial") || tt.HasText("Interface theme") {
		t.Fatal("global settings visible in session")
	}
	reach("CRT Amber")
	tt.Frame()
	if session.prefs.Palette != "CRT Amber" || saved().ColorScheme != "Dracula" {
		t.Fatalf("session %q global %q", session.prefs.Palette, saved().ColorScheme)
	}
	click("Terminal")
	tt.Frame()
	reach("Open links")
	tt.Frame()
	if !session.prefs.OpenLinks || saved().OpenLinks {
		t.Fatal("session link setting leaked")
	}
	click("Use global settings")
	tt.Frame()
	if session.override.Peek() != nil || session.prefs != a.prefs {
		t.Fatal("failed to restore global settings")
	}
	a.openSettings()
	tt.Frame()
	if !tt.HasText("Serial") {
		t.Fatal("global sections missing")
	}
	click("Close settings")
	tt.Frame()
	if a.settings.open.Peek() {
		t.Fatal("settings stayed open")
	}
}

// Another section, or a session's settings, shows from the top, and a change
// to a setting leaves the scroll where it is.
func TestSettingsSectionsStartAtTheTop(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}, nil)
	tt := ui.NewTester(a.settingsView, 900, 360)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v", label, err)
		}
		tt.Frame()
	}
	at := func(label string) float32 {
		t.Helper()
		r, ok := tt.Find(label)
		if !ok {
			t.Fatalf("no %q: %q", label, tt.Texts())
		}
		return r.Y
	}
	scroll := func(by float32) {
		tt.Scroll(ui.Point{X: 500, Y: 200}, 0, by)
		tt.Frame()
	}
	a.openSettings()
	tt.Frame()
	top := at("Interface theme")
	scroll(400)
	if at("Interface theme") >= top {
		t.Fatal("the page did not scroll")
	}
	click("Terminal")
	heading := at("Cursor")
	click("Bar")

	scroll(100)
	moved := at("Cursor")
	if moved >= heading {
		t.Fatal("the page did not scroll")
	}
	click("Copy on select")
	<-a.group.settingsSaved
	tt.Frame()
	if at("Cursor") != moved {
		t.Fatalf("a change moved the page from %v to %v", moved, at("Cursor"))
	}

	// The same section of a session's settings, and back.
	click("Appearance")
	scroll(400)
	a.openSettingsFor(&tab{title: ui.NewSignal("Test session"), override: ui.NewSignal[*storage.Settings](nil), prefs: a.prefs})
	tt.Frame()
	if y := at("Terminal theme"); y < 60 || y > 200 {
		t.Fatalf("the session's page starts scrolled: heading at %v", y)
	}
}

func TestOldSettingsGetNewDefaults(t *testing.T) {
	var settings storage.Settings
	if err := settings.UnmarshalJSON([]byte(`{"light_ui":true,"font_size":16}`)); err != nil {
		t.Fatal(err)
	}
	if !settings.LightUI || settings.FontSize != 16 || settings.LineHeight != 1 || !settings.Ligatures || !settings.OpenLinks || settings.FontFamily != "" {
		t.Fatalf("%+v", settings)
	}
}

func TestSplitAsksForSession(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	a := newNativeApp(w, terminal.Load())
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	var ids []string
	for range 2 {
		info, err := w.createSession(sessionOptions{})
		if err != nil {
			t.Skipf("no local shell: %v", err)
		}
		sess := w.lookup(info.ID)
		t.Cleanup(func() {
			if tb := a.tab(info.ID); tb != nil {
				a.closeTab(tb)
			} else {
				sess.cancel()
			}
			select {
			case <-sess.done:
			case <-time.After(10 * time.Second):
				t.Error("session shutdown did not finish")
			}
		})
		a.update(func() { a.registerWithSettings(info, nil) })
		ids = append(ids, info.ID)
	}
	a.update(func() { a.show(ids[0]) })
	tt.Frame()

	// Cancel: nothing opens, nothing splits.
	a.update(func() { a.splitActive("horizontal") })
	tt.Frame()
	if !tt.HasText("Split pane") || !tt.HasText("New connection…") {
		t.Fatal("split dialog not shown")
	}
	if err := tt.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if len(a.tabs.Peek()) != 2 || len(a.layouts.Peek()) != 0 || a.splitReq != nil {
		t.Fatalf("cancel: %d tabs, layouts %v", len(a.tabs.Peek()), a.layouts.Peek())
	}

	// Picking the other open session puts it beside the active one.
	a.update(func() { a.splitActive("vertical") })
	tt.Frame()
	if err := tt.Click("Use Local shell"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	tree := a.tree(ids[0])
	if len(a.tabs.Peek()) != 2 || a.active.Peek() != ids[1] || tree == nil || !tree.vertical || tree.first.id != ids[0] || tree.second.id != ids[1] {
		t.Fatalf("split: active %q, tree %+v", a.active.Peek(), tree)
	}
}

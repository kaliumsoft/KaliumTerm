package native

import (
	"bytes"
	"context"
	"errors"
	"image/png"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/internal/vt5250"
	"kaliumterm/storage"
)

func TestSafeHostURL(t *testing.T) {
	for link, want := range map[string]bool{
		"http://example.com": true, "https://example.com/a?b=1": true, "mailto:a@example.com": true,
		"file:///etc/passwd": false, "/bin/sh": false, "ms-settings:x": false, "mailto:a@b.com?attach=/etc/passwd": false,
		"mailto:x": false, "javascript:alert(1)": false, "https:///x": false,
	} {
		if safeHostURL(link) != want {
			t.Errorf("%s: want %v", link, want)
		}
	}
}

func testScreen() kalium5250.Screen {
	sc := kalium5250.Screen{Rows: 24, Cols: 80, Cells: make([]kalium5250.Cell, 24*80)}
	for i := range sc.Cells {
		sc.Cells[i].Rune = ' '
	}
	for i, r := range []rune(`A(é)\日secret`) {
		sc.Cells[i].Rune = r
	}
	for i := 6; i < 20; i++ {
		sc.Cells[i].Hidden = true
	}
	return sc
}

func TestScreenExports(t *testing.T) {
	sc := testScreen()
	pdf := screenPDF(sc)
	if !bytes.HasPrefix(pdf, []byte("%PDF-1.4")) || !bytes.HasSuffix(pdf, []byte("%%EOF\n")) ||
		!bytes.Contains(pdf, []byte("(A\\(\xe9\\)\\\\?) Tj")) || bytes.Contains(pdf, []byte("secret")) {
		t.Fatalf("pdf: %q", pdf)
	}
	data, err := screenPNG(sc)
	if err != nil {
		t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil || img.Bounds().Dx() != 2*(80*10+16) {
		t.Fatalf("png: %v %v", err, img.Bounds())
	}
	drawn := false
	for x := range img.Bounds().Dx() {
		for y := range 60 {
			r, g, _, _ := img.At(x, y).RGBA()
			drawn = drawn || g > 0x8000 && r < 0x8000
		}
	}
	if !drawn {
		t.Error("no text in the image")
	}
}

func TestWriteNewFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a")
	if err := writeNewFile(path, []byte("one")); err != nil {
		t.Fatal(err)
	}
	err := writeNewFile(path, []byte("two"))
	if got, _ := os.ReadFile(path); !errors.Is(err, fs.ErrExist) || string(got) != "one" {
		t.Fatalf("%v %q", err, got)
	}
}

func TestView5250Saved(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	if err := w.editView(func(v *vt5250.View) { v.Ruler, v.HiddenKeys = true, []string{"help"} }); err != nil {
		t.Fatal(err)
	}
	if view := (&workspace{store: store}).View(); !view.Ruler || !slices.Equal(view.HiddenKeys, []string{"help"}) {
		t.Fatalf("%+v", view)
	}
	if err := w.editView(func(v *vt5250.View) { v.Group = "." }); err == nil {
		t.Fatal("the same separator twice")
	}
}

// Against a synthetic host with the real terminal widget: a drag selects a
// rectangle, and the actions copy it, save it and open the hex map.
func TestScreenActions(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := tn5250Listener(t)
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	info, err := w.createSession(sessionOptions{Protocol: "5250", Address: "127.0.0.1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	sess := w.lookup(info.ID)
	t.Cleanup(func() {
		_ = w.closeSession(info.ID)
		<-sess.done
	})
	midrange := sess.input.(*vt5250.Terminal)
	a := newNativeApp(w, nil)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		a.registerWithSettings(sess.info, nil)
		a.show(sess.info.ID)
	})
	for range 3 {
		tt.Frame()
	}
	tb := a.tab(sess.info.ID)
	t.Cleanup(func() { _ = tb.term.Close() })
	wait := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			if ctx.Err() != nil {
				t.Fatal("no " + what)
			}
			time.Sleep(10 * time.Millisecond)
			tt.Frame()
		}
	}
	wait("screen", func() bool { return strings.Contains(tb.term.Text(), "HELLO") })

	area, _ := tt.Find("Session output")
	tt.Drag(ui.Point{X: area.X + 10, Y: area.Y + 8}, ui.Point{X: area.X + 200, Y: area.Y + 60})
	wait("selection", func() bool { _, ok := midrange.Selected(); return ok })

	a.update(func() { a.screenAction(tb, midrange, "copy-screen") })
	tt.Frame()
	if !strings.Contains(tt.Clipboard(), "HELLO") {
		t.Errorf("clipboard %q", tt.Clipboard())
	}
	midrange.Do("copy-selection") // as a bound key does
	wait("the selection copied", func() bool { return !strings.HasPrefix(tt.Clipboard(), "\n HELLO\n\n") })

	midrange.Do("toggle-ruler")
	wait("ruler", func() bool { return w.View().Ruler })

	path := filepath.Join(t.TempDir(), "screen.txt")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	pick := pickScreenSave
	t.Cleanup(func() { pickScreenSave = pick })
	pickScreenSave = func(*mygo.Window, string, string) (string, error) { return path, nil }
	a.update(func() { a.screenAction(tb, midrange, "save-text") })
	wait("question", func() bool { _, ok := tt.Find("Replace the file?"); return ok })
	if got, _ := os.ReadFile(path); string(got) != "keep" {
		t.Fatalf("overwritten without asking: %q", got)
	}
	if err := tt.Click("Replace"); err != nil {
		t.Fatal(err)
	}
	wait("the file", func() bool { got, _ := os.ReadFile(path); return strings.Contains(string(got), "HELLO") })

	a.update(func() { a.screenAction(tb, midrange, "hex-map") })
	tt.Frame()
	if err := tt.Click("Type {, hex C0"); err != nil {
		t.Fatal(err)
	}
	if a.hexMap.Peek() != nil {
		t.Error("the hex map stays open")
	}

	a.update(func() {
		if err := w.editView(func(v *vt5250.View) { v.HiddenKeys = []string{"help"} }); err != nil {
			t.Error(err)
		}
		a.settings.midrange.version.Update(func(v int) int { return v + 1 })
	})
	tt.Frame()
	if _, ok := tt.AccessByRole(ui.RoleButton, "Help"); ok {
		t.Error("a hidden keypad button shows")
	}
	if _, ok := tt.AccessByRole(ui.RoleButton, "Clear"); !ok {
		t.Error("the other buttons are gone")
	}
}

func TestScreenSettings(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
	a := newNativeApp(w, nil)
	tt := ui.NewTester(func() {
		ui.ScrollView().Style(s.Height(s.Fill)).Children(func() { a.screenSettings(w.View()) })
	}, 800, 2000)
	t.Cleanup(tt.Close)
	for _, name := range []string{"Ruler", "Help"} {
		if err := tt.Click(name); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	if view := w.View(); !view.Ruler || !slices.Equal(view.HiddenKeys, []string{"help"}) {
		t.Fatalf("%+v", view)
	}
}

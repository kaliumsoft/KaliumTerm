package native

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"
	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/internal/vt5250"
	"kaliumterm/storage"
)

func TestMacrosAndKeysRoundTrip(t *testing.T) {
	w := newTestWorkspace(t)
	if err := w.store.Update(func(data *storage.Data) error {
		data.Hosts = append(data.Hosts, storage.Host{ID: "h", Protocol: storage.Protocol5250, Address: "a", Macro: "on"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if w.Binding("F1") != "f1" || w.Binding("Ctrl+A") != "prefix" {
		t.Fatal("no defaults")
	}
	steps := []vt5250.Step{{Action: "type", Text: "go"}, {Action: "enter"}}
	for _, err := range []error{
		w.saveMacro("on", steps),
		w.bindKey("F1", vt5250.MacroBinding+"on"),
		w.bindKey("Ctrl+B", "clear"),
		w.bindKey("F2", ""),
		w.renameMacro("on", "sign on"),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"sign on", "", " x", "None", strings.Repeat("x", 65)} {
		if w.saveMacro(name, steps) == nil {
			t.Errorf("saved as %q", name)
		}
	}
	again := &workspace{store: w.store} // read from the file
	macro, ok := again.Macro("sign on")
	if !ok || !slices.Equal(macro.Steps, steps) || again.Binding("F1") != "macro:sign on" ||
		again.Binding("Ctrl+B") != "clear" || again.Binding("F2") != "" || again.Binding("F3") != "f3" {
		t.Fatalf("round trip: %+v %v", macro, ok)
	}
	if host, _ := w.store.Host("h"); host.Macro != "sign on" {
		t.Fatalf("host keeps %q", host.Macro)
	}
	info, err := os.Stat(w.tn5250Path())
	if err != nil || runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("permissions: %v %v", info, err)
	}
	if err := w.renameMacro("sign on", ""); err != nil {
		t.Fatal(err)
	}
	if host, _ := w.store.Host("h"); host.Macro != "" || w.Binding("F1") != "f1" {
		t.Fatalf("delete left %q, %q", host.Macro, w.Binding("F1"))
	}
	if err := w.resetKeys(); err != nil || w.Binding("F2") != "f2" || w.Binding("Ctrl+B") != "" {
		t.Fatalf("reset: %v", err)
	}
}

func TestCorruptMacroFileIsKept(t *testing.T) {
	w := newTestWorkspace(t)
	path := filepath.Join(w.store.Dir(), tn5250File)
	for _, bad := range []string{"{", `{"keys":{"F1":"nothing"}}`, `{"macros":[{"name":""}]}`, strings.Repeat(" ", maxTN5250File+1)} {
		if err := os.WriteFile(path, []byte(bad), 0o600); err != nil {
			t.Fatal(err)
		}
		if w.Binding("F1") != "f1" {
			t.Error("no defaults for a corrupt file")
		}
		if _, _, err := w.tn5250Data(); err == nil || !strings.Contains(err.Error(), path) {
			t.Errorf("error %v", err)
		}
		if w.bindKey("F1", "clear") == nil || w.resetKeys() == nil {
			t.Error("a corrupt file was written")
		}
		if got, _ := os.ReadFile(path); string(got) != bad {
			t.Errorf("file changed: %.40q", got)
		}
	}
}

// screenOnly is a 5250 session with an empty screen.
type screenOnly struct{ vt5250.Session }

func (screenOnly) Done() <-chan struct{}    { return nil }
func (screenOnly) Updates() <-chan struct{} { return nil }
func (screenOnly) Close() error             { return nil }
func (screenOnly) Snapshot() kalium5250.Screen {
	return kalium5250.Screen{Rows: 1, Cols: 1, Cells: []kalium5250.Cell{{Rune: ' '}}}
}

type keyLog chan string

func (l keyLog) Binding(key string) string         { l <- key; return "" }
func (l keyLog) Macro(string) (vt5250.Macro, bool) { return vt5250.Macro{}, false }
func (l keyLog) View() vt5250.View                 { return vt5250.View{} }

// Every key the editor accepts must reach a session under the same name.
func TestBindableKeysReachTheSession(t *testing.T) {
	names := make(keyLog, 16)
	midrange := vt5250.New(screenOnly{}, 2, 80)
	midrange.Library = names
	term, err := terminal.New(terminal.Options{Conn: midrange})
	if err != nil {
		t.Fatal(err)
	}
	tt := ui.NewTester(func() { terminal.View(term).Label("t").Focus() }, 600, 400)
	defer tt.Close()
	for range 3 {
		tt.Frame()
	}
	time.Sleep(100 * time.Millisecond) // the terminal reads the setup
	tt.Frame()
	accepted := 0
	for key := ui.Key(1); key < 200; key++ {
		for _, mods := range []ui.Modifiers{0, ui.Shift, ui.Ctrl, ui.Alt, ui.Ctrl | ui.Shift, ui.Alt | ui.Shift, ui.Ctrl | ui.Alt, ui.Ctrl | ui.Alt | ui.Shift} {
			want, refusal := keyName(mods, key)
			if (want == "") == (refusal == "") {
				t.Fatalf("%v %v: %q %q", mods, key, want, refusal)
			}
			if want == "" {
				continue
			}
			accepted++
			for len(names) > 0 {
				<-names
			}
			tt.Key(mods, key)
			select {
			case got := <-names:
				if got != want {
					t.Errorf("%s arrives as %s", want, got)
				}
			case <-time.After(time.Second):
				t.Errorf("%s does not arrive", want)
			}
		}
	}
	// The defaults can all be bound again.
	if accepted < 80 {
		t.Errorf("only %d keys accepted", accepted)
	}
}

func TestRefusedKeys(t *testing.T) {
	for _, key := range []struct {
		mods ui.Modifiers
		key  ui.Key
	}{{0, ui.KeyA}, {ui.Ctrl, ui.KeyI}, {ui.Ctrl, ui.KeyM}, {ui.Ctrl | ui.Shift, ui.KeyT}, {ui.Ctrl | ui.Shift, ui.KeyC},
		{ui.Shift, ui.KeyInsert}, {ui.Super, ui.KeyF1}, {ui.Ctrl, ui.KeyComma}, {ui.Ctrl, ui.KeyBackspace}, {ui.Alt, ui.KeyEnter}} {
		if runtime.GOOS == "darwin" && key.key == ui.KeyInsert {
			continue // macOS does not paste with it, so it can be bound
		}
		if name, refusal := keyName(key.mods, key.key); name != "" || refusal == "" {
			t.Errorf("%v %v: accepted as %s", key.mods, key.key, name)
		}
	}
}

func TestMacroOnConnectAndSettings(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	port, typed := tn5250Listener(t)
	w := newTestWorkspace(t)
	w.ctx, w.sessions = ctx, make(map[string]*session)
	if err := w.saveMacro("hello", []vt5250.Step{{Action: "type", Text: "AB"}, {Action: "enter"}}); err != nil {
		t.Fatal(err)
	}
	host := storage.Host{Protocol: storage.Protocol5250, Macro: "hello"}
	info, err := w.createSession(sessionOptions{Protocol: "5250", Address: "127.0.0.1", Port: port, mainframe: host})
	if err != nil {
		t.Fatal(err)
	}
	sess := w.lookup(info.ID)
	t.Cleanup(func() {
		_ = w.closeSession(info.ID)
		<-sess.done
	})
	select {
	case got := <-typed:
		if !strings.Contains(string(got), "\xc1\xc2") {
			t.Fatalf("sent %x", got)
		}
	case <-ctx.Done():
		t.Fatal("the macro typed nothing")
	}

	a := newNativeApp(w, nil)
	a.openSettings()
	a.settings.section.Set("5250")
	tt := ui.NewTester(a.settingsView, 900, 3000)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		tt.Frame()
	}
	tt.Frame()
	click("Add a key to hello")
	tt.Key(ui.Ctrl, ui.KeyB)
	tt.Frame()
	if w.Binding("Ctrl+B") != "macro:hello" {
		t.Fatalf("not bound: %q", w.Binding("Ctrl+B"))
	}
	click("Add a key to hello")
	tt.Key(0, ui.KeyF1)
	tt.Frame()
	if w.Binding("F1") != "f1" {
		t.Fatal("a conflict was taken silently")
	}
	click("Move it here")
	if w.Binding("F1") != "macro:hello" {
		t.Fatalf("not moved: %q", w.Binding("F1"))
	}
	click("Delete hello")
	if _, ok := w.Macro("hello"); !ok {
		t.Fatal("deleted without asking")
	}
	click("Confirm delete hello")
	if _, ok := w.Macro("hello"); ok || w.Binding("F1") != "f1" {
		t.Fatal("not deleted")
	}
}

func newTestWorkspace(t *testing.T) *workspace {
	t.Helper()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return &workspace{ctx: t.Context(), store: store}
}

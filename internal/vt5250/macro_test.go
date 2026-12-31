package vt5250

import (
	"encoding/json"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

// hostFake is fake, safe to change while a macro plays: Enter locks the
// keyboard until the test unlocks it.
type hostFake struct {
	mu   sync.Mutex
	done chan struct{}
	*fake
}

func newHostFake() *hostFake { return &hostFake{done: make(chan struct{}), fake: newFake(24, 80, 80)} }

func (h *hostFake) Done() <-chan struct{} { return h.done }
func (h *hostFake) Snapshot() kalium5250.Screen {
	h.mu.Lock()
	defer h.mu.Unlock()
	sc := h.sc
	sc.Cells = slices.Clone(sc.Cells)
	return sc
}
func (h *hostFake) Type(s string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.fake.Type(s)
}
func (h *hostFake) Tab() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.do("Tab")
}
func (h *hostFake) Enter() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sc.Lock = kalium5250.LockSystem
	return h.do("Enter")
}
func (h *hostFake) lock(l kalium5250.Lock) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.sc.Lock = l
}
func (h *hostFake) actions() string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return strings.Join(h.got, " ")
}

type library map[string]Macro

func (l library) Binding(key string) string {
	if key == "F12" {
		return MacroBinding + "m"
	}
	return DefaultKeys()[key]
}
func (l library) Macro(name string) (Macro, bool) { m, ok := l[name]; return m, ok }
func (l library) View() View                      { return View{} }

func await(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for range 500 {
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out waiting for " + what)
}

func TestRecordExcludesHiddenFields(t *testing.T) {
	f := newFake(24, 80, 80)
	for i := 10; i < 20; i++ {
		f.sc.Cells[i].Hidden = true
	}
	term := New(f, 25, 80)
	term.Record()
	term.Write([]byte("user\t\x1b[<0;11;1M"))
	f.sc.Cursor = 10 // the password field
	term.Write([]byte("secret\r"))
	term.Write([]byte("\x1b[200~more\x1b[201~"))
	steps := term.Recorded()
	want := []Step{{Action: "type", Text: "user"}, {Action: "tab"}, {Action: "cursor", Col: 10}, {Action: "password"}}
	if !slices.Equal(steps, want) {
		t.Fatalf("recorded %+v", steps)
	}
	saved, _ := json.Marshal(steps)
	if strings.Contains(string(saved), "secret") || strings.Contains(string(saved), "more") {
		t.Fatalf("hidden text recorded: %s", saved)
	}
	if state := term.State(); !state.Sealed || !state.Recording || !strings.Contains(state.Message, "Hidden") {
		t.Fatalf("state %+v", state)
	}
	term.StopRecording()
	if len(term.Recorded()) != 0 || term.State() != (MacroState{}) {
		t.Fatal("recording not dropped")
	}
}

func TestPlaybackWaitsForUnlock(t *testing.T) {
	h := newHostFake()
	h.sc.Lock = kalium5250.LockSystem
	term := New(h, 25, 80)
	term.Library = library{"m": {Name: "m", Steps: []Step{{Action: "type", Text: "ab"}, {Action: "enter"}, {Action: "tab"}}}}
	term.Write([]byte("\x1b[24~")) // bound to the macro
	time.Sleep(60 * time.Millisecond)
	if got := h.actions(); got != "" {
		t.Fatalf("played on a locked keyboard: %q", got)
	}
	h.lock(kalium5250.Unlocked)
	await(t, "Enter", func() bool { return h.actions() == "a b Enter" })
	time.Sleep(60 * time.Millisecond)
	if got := h.actions(); got != "a b Enter" || term.State().Step != 2 {
		t.Fatalf("did not wait after Enter: %q %+v", got, term.State())
	}
	if out := string(term.render()); !strings.Contains(out, "MACRO 2/3") {
		t.Fatalf("no progress in %q", out)
	}
	h.lock(kalium5250.Unlocked)
	await(t, "the end", func() bool { return term.State() == MacroState{} })
	if got := h.actions(); got != "a b Enter Tab" {
		t.Fatalf("got %q", got)
	}
}

func TestPlaybackStops(t *testing.T) {
	macro := library{"m": {Name: "m", Steps: []Step{{Action: "enter"}, {Action: "tab"}}}}
	for _, test := range []struct {
		name, message string
		stop          func(*Terminal, *hostFake)
	}{
		{"cancel", "cancelled", func(term *Terminal, _ *hostFake) { term.CancelPlay() }},
		{"a key", "cancelled", func(term *Terminal, _ *hostFake) { term.Write([]byte("x")) }},
		{"keypad", "cancelled", func(term *Terminal, _ *hostFake) { term.Do("tab") }},
		{"lock error", "host error", func(_ *Terminal, h *hostFake) { h.lock(kalium5250.LockHost) }},
		{"session end", "session ended", func(_ *Terminal, h *hostFake) { close(h.done) }},
	} {
		h := newHostFake()
		term := New(h, 25, 80)
		term.Library = macro
		term.Play("m")
		await(t, "Enter", func() bool { return h.actions() == "Enter" })
		test.stop(term, h)
		await(t, test.name, func() bool { return term.State().Playing == "" })
		if got := term.State().Message; !strings.Contains(got, test.message) {
			t.Errorf("%s: message %q", test.name, got)
		}
		if got := h.actions(); got != "Enter" {
			t.Errorf("%s: actions %q", test.name, got)
		}
	}
}

func TestPlaybackLeavesHiddenFields(t *testing.T) {
	for _, steps := range [][]Step{
		{{Action: "password"}, {Action: "enter"}},
		{{Action: "type", Text: "x"}}, // the screen differs: the field is hidden now
	} {
		h := newHostFake()
		h.sc.Cells[0].Hidden = true
		term := New(h, 25, 80)
		term.Library = library{"m": {Name: "m", Steps: steps}}
		term.Play("m")
		await(t, "the end", func() bool { return term.State().Playing == "" })
		if got := h.actions(); got != "" || !strings.Contains(term.State().Message, "password") {
			t.Errorf("%+v: %q %+v", steps, got, term.State())
		}
	}
}

func TestCopiedKeysPlayNoMacro(t *testing.T) {
	h := newHostFake()
	term := New(h, 25, 80)
	term.Library = library{"m": {Name: "m", Steps: []Step{{Action: "tab"}}}}
	term.WriteCopied([]byte("\x1b[24~"))
	if term.State() != (MacroState{}) || h.actions() != "" {
		t.Fatalf("copied key played: %+v %q", term.State(), h.actions())
	}
}

func TestDefaultKeys(t *testing.T) {
	for key, binding := range DefaultKeys() {
		if !KnownBinding(binding) {
			t.Errorf("%s: unknown %q", key, binding)
		}
	}
	keys := Keys(map[string]string{"F1": "", "F2": "clear"})
	if _, ok := keys["F1"]; ok || keys["F2"] != "clear" || keys["F3"] != "f3" {
		t.Fatalf("changes: %v", keys)
	}
}

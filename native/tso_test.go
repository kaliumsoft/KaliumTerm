package native

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"

	"github.com/egoist/mygo/ui"
)

// fakeTSO shows the next of pages at each Enter.
type fakeTSO struct {
	screen string
	pages  []string
	typed  []string
	sent   int // Type, Enter and Clear calls
}

func (f *fakeTSO) Snapshot() kalium3270.Screen {
	sc := kalium3270.Screen{Rows: 24, Cols: 80, Cells: make([]kalium3270.Cell, 24*80)}
	for row, line := range strings.Split(f.screen, "\n") {
		for col, r := range line {
			sc.Cells[row*80+col].Rune = r
		}
	}
	return sc
}

func (f *fakeTSO) Type(text string) error {
	f.sent++
	f.screen, f.typed = text, append(f.typed, text)
	return nil
}

func (f *fakeTSO) Clear() error { f.sent++; f.screen = ""; return nil }

func (f *fakeTSO) Enter() error {
	f.sent++
	if len(f.pages) > 0 {
		f.screen, f.pages = f.pages[0], f.pages[1:]
	}
	return nil
}

func quickTSO(t *testing.T) {
	quiet, limit := tsoQuiet, tsoLimit
	tsoQuiet, tsoLimit = 8*time.Millisecond, 200*time.Millisecond
	t.Cleanup(func() { tsoQuiet, tsoLimit = quiet, limit })
}

func TestTSOMembersPaged(t *testing.T) {
	quickTSO(t)
	f := &fakeTSO{screen: "READY", pages: []string{
		"LISTDS 'SYS2.JCLLIB' MEMBERS\n SYS2.JCLLIB\n --RECFM-LRECL-BLKSIZE-DSORG\n   FB    80    27920   PO\n --VOLUMES--\n   TK5RES\n --MEMBERS--\n   $$$INDEX\n   ADDUSER\n ***",
		"   BACKUP\n   COMPRESS\n READY",
	}}
	d, err := tsoMembers(t.Context(), f, "SYS2.JCLLIB")
	want := []string{"$$$INDEX", "ADDUSER", "BACKUP", "COMPRESS"}
	if err != nil || d.Sequential || !slices.Equal(d.Members, want) {
		t.Fatalf("%+v, %v", d, err)
	}
	if !slices.Equal(f.typed, []string{"LISTDS 'SYS2.JCLLIB' MEMBERS"}) || f.sent != 4 { // Clear, Type, Enter, Enter
		t.Fatalf("typed %q, %d sends", f.typed, f.sent)
	}
}

func TestTSOListings(t *testing.T) {
	quickTSO(t)
	f := &fakeTSO{screen: "READY", pages: []string{
		"LISTCAT LEVEL(HERC01)\n NONVSAM ------- HERC01.TEST.ASM\n      IN-CAT --- SYS1.UCAT.TSO\n NONVSAM ------- HERC01.JCL\n      IN-CAT --- SYS1.UCAT.TSO\n READY",
	}}
	names, err := tsoDatasets(t.Context(), f, "HERC01")
	if err != nil || !slices.Equal(names, []string{"HERC01.JCL", "HERC01.TEST.ASM"}) {
		t.Fatalf("%q, %v", names, err)
	}
	f = &fakeTSO{screen: "READY", pages: []string{"LISTDS 'HERC01.NOPE' MEMBERS\n DATA SET 'HERC01.NOPE' NOT IN CATALOG\n READY"}}
	if _, err := tsoMembers(t.Context(), f, "HERC01.NOPE"); err == nil || err.Error() != "DATA SET 'HERC01.NOPE' NOT IN CATALOG" {
		t.Fatal(err)
	}
	f = &fakeTSO{screen: "READY", pages: []string{" HERC01.SEQ\n --RECFM-LRECL-BLKSIZE-DSORG\n   FB    80    3120    PS\n READY"}}
	if d, err := tsoMembers(t.Context(), f, "HERC01.SEQ"); err != nil || !d.Sequential {
		t.Fatalf("%+v, %v", d, err)
	}
}

func TestTSOUnrecognizedScreenSendsNothingMore(t *testing.T) {
	quickTSO(t)
	f := &fakeTSO{screen: "EDIT ---- HERC01.X ----\n COMMAND ===>"}
	if _, err := tsoDelete(t.Context(), f, "HERC01.X"); !errors.Is(err, errUnrecognized) || f.sent != 0 {
		t.Fatal(err, f.sent)
	}
	f = &fakeTSO{screen: "READY", pages: []string{"ENTER DATA SET NAME -"}}
	if _, err := tsoDelete(t.Context(), f, "HERC01.X"); !errors.Is(err, errUnrecognized) || f.sent != 3 {
		t.Fatal(err, f.sent)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	f = &fakeTSO{screen: "READY"}
	if _, err := tsoDelete(ctx, f, "HERC01.X"); !errors.Is(err, context.Canceled) || f.sent != 0 {
		t.Fatal(err, f.sent)
	}
}

func TestHostNames(t *testing.T) {
	for _, name := range []string{"HERC01.X", "herc01.x(mem)", "A.$B.#C.@D-E", "SYS2.JCLLIB($$$INDEX)"} {
		if _, _, err := parseHostName(name); err != nil {
			t.Error(name, err)
		}
	}
	long := strings.Repeat("ABCDEFGH.", 5) + "A"
	for _, name := range []string{"", "1A.B", "A..B", "ABCDEFGHI", long, "A.B(1X)", "A.B(ABCDEFGHI)", "A.B(X", "A.B(X))", "A' X", "A.B(A-B)", "A;B"} {
		if _, _, err := parseHostName(name); err == nil {
			t.Error(name, "accepted")
		}
	}
	for file, want := range map[string]string{"hello-world.jcl": "HELLOWOR", "1st.txt": "ST", "...": "FILE", ".env": "ENV"} {
		if got := suggestName(file); got != want {
			t.Errorf("%s: %s, want %s", file, got, want)
		}
	}
}

func TestHostDeleteAsksFirst(t *testing.T) {
	port := tn3270Listener(t)
	options, _, err := connectRequest("3270", "127.0.0.1", strconv.Itoa(int(port)))
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session)}
	info, err := w.createSession(options)
	if err != nil {
		t.Fatal(err)
	}
	sess := w.lookup(info.ID)
	t.Cleanup(func() { _ = w.closeSession(info.ID); <-sess.done })
	a := newNativeApp(w, nil)
	a.registerWithSettings(info, nil)
	tab := a.tab(info.ID)
	t.Cleanup(func() { _ = tab.term.Close() })
	h := a.openHostFiles(tab)
	tt := ui.NewTester(h.view, 1100, 700)
	t.Cleanup(tt.Close)
	tt.Frame()
	h.cache["HERC01.X"] = tsoDataset{Members: []string{"MEM"}}
	h.enter("HERC01.X", "")
	h.cursor.Set("MEM")
	tt.Frame()
	if err := tt.Click("Delete"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	p := h.v.prompt.Peek()
	if p == nil || len(p.buttons) != 1 || !p.buttons[0].danger || !strings.Contains(p.message, "HERC01.X(MEM)") || tab.transfer.Peek() != nil {
		t.Fatalf("delete without a destructive confirmation: %+v", p)
	}
}

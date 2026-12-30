package native

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	kalium3270 "github.com/kaliumsoft/Kalium3270"

	"github.com/egoist/mygo/ui"
)

type fakeTransfer struct {
	done chan struct{}
	n    int
	err  error
}

func (f fakeTransfer) Bytes() int64             { return int64(f.n) }
func (f fakeTransfer) Updates() <-chan struct{} { return nil }
func (f fakeTransfer) Done() <-chan struct{}    { return f.done }
func (f fakeTransfer) Err() error               { return f.err }

func TestRunTransferDownload(t *testing.T) {
	broken := errors.New("broken")
	for name, tc := range map[string]struct {
		data    string
		err     error
		want    string
		partial bool
	}{
		"success":      {"new", nil, "new", false},
		"failure":      {"ne", broken, "old", true},
		"empty failed": {"", broken, "old", false},
	} {
		dir := t.TempDir()
		local := filepath.Join(dir, "file")
		if err := os.WriteFile(local, []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		partial, err := runTransfer(t.Context(), func(_ context.Context, cfg kalium3270.TransferConfig) (transferHandle, error) {
			n, err := io.WriteString(cfg.Destination, tc.data)
			done := make(chan struct{})
			close(done)
			return fakeTransfer{done, n, tc.err}, err
		}, kalium3270.TransferConfig{}, false, local, func(transferProgress) {})
		got, _ := os.ReadFile(local)
		if !errors.Is(err, tc.err) || string(got) != tc.want || (partial != "") != tc.partial {
			t.Errorf("%s: %q, partial %q, %v", name, got, partial, err)
		}
		entries, _ := os.ReadDir(dir)
		if want := 1 + map[bool]int{true: 1}[tc.partial]; len(entries) != want {
			t.Errorf("%s: %d files, want %d", name, len(entries), want)
		}
		if info, err := os.Stat(local); tc.err == nil && (err != nil || info.Mode().Perm()&0o077 != 0) && os.PathSeparator == '/' {
			t.Errorf("%s: mode %v, %v", name, info.Mode(), err)
		}
	}
}

func TestUploadAsksToConfirm(t *testing.T) {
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
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		a.registerWithSettings(info, nil)
		a.show(info.ID)
	})
	tt.Frame()
	tab := a.tab(info.ID)
	t.Cleanup(func() { _ = tab.term.Close() })
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("IND$FILE transfer…")
	f := a.transferring.Peek()
	f.direction.Set(transferUpload)
	f.hostFile.Set("TEST.DATA")
	f.uploadFrom.Set(filepath.Join(t.TempDir(), "file"))
	tt.Frame() // the upload fields move the buttons
	click("Start transfer")
	if r := a.confirming.Peek(); r == nil || !r.destructive || tab.transfer.Peek() != nil {
		t.Fatalf("upload without a destructive confirmation: %+v", r)
	}
}

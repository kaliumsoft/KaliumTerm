package native

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestDownloadUniqueConcurrentAndCancel(t *testing.T) {
	f, server := fakeRemote(t)
	server.files["/report.txt"] = []byte("complete")
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "report.txt"), "original", 0600)
	results := make(chan string, 2)
	failures := make(chan error, 2)
	for range 2 {
		go func() {
			name, err := downloadUnique(t.Context(), f, "/report.txt", dir, "report.txt", func(int) error { return nil })
			results <- name
			failures <- err
		}()
	}
	first, second := <-results, <-results
	if first == second {
		t.Fatal("same destination")
	}
	for range 2 {
		if err := <-failures; err != nil {
			t.Fatal(err)
		}
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "report.txt")); string(raw) != "original" {
		t.Fatal("original replaced")
	}
	for _, name := range []string{first, second} {
		if raw, _ := os.ReadFile(name); string(raw) != "complete" {
			t.Fatal("incomplete download")
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	_, err := downloadUnique(ctx, f, "/report.txt", dir, "canceled.txt", func(int) error { cancel(); return ctx.Err() })
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "canceled.txt")); !os.IsNotExist(err) {
		t.Fatal("canceled file published")
	}
	noPartialFiles(t, dir, server)
}

func TestDownloadWindowCloseAndQuit(t *testing.T) {
	l := newLinkTest(t, linkSession)
	canceled := false
	d := &linkDownload{busy: ui.NewSignal(true), cancel: func() { canceled = true }}
	b := l.a.openWindow(nil)
	b.downloads.Set([]*linkDownload{d})
	if !b.closeBlocked() {
		t.Fatal("window close did not warn")
	}
	b.confirming.Peek().onOK()
	if !canceled {
		t.Fatal("download survived close")
	}
}

func TestDownloadContinuesAfterFilesLogin(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/report.txt"] = []byte("report")
	d := &linkDownload{a: l.a, target: fileTarget{Destination: "me@box.test"}, title: "box", name: "/report.txt", folder: filepath.Join(l.home, "Downloads"), status: ui.NewSignal(""), busy: ui.NewSignal(true), progress: ui.NewSignal(transferProgress{})}
	l.a.downloads.Set([]*linkDownload{d})
	d.waitForFiles()
	v := l.a.group.files[0]
	v.session, v.right.files = l.remote, l.remote
	tt := ui.NewTester(v.view, 1100, 700)
	defer tt.Close()
	waitFrames(t, tt, "listing", func() bool { return v.right.dir != "" })
	waitFrames(t, l.main, "download after login", func() bool { return !d.busy.Peek() })
	if d.path == "" {
		t.Fatal(d.status.Peek())
	}
	if got, _ := os.ReadFile(d.path); string(got) != "report" {
		t.Fatal("missing file")
	}
}

package native

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// folderTest is an app with two saved SSH hosts and a temporary home.
type folderTest struct {
	*testing.T
	a         *nativeApp
	tt        *ui.Tester
	downloads string
}

func newFolderTest(t *testing.T) *folderTest {
	t.Helper()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	downloads := filepath.Join(home, "Downloads")
	useDownloads(t, downloads)
	if err := os.Mkdir(downloads, 0o755); err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
	for _, host := range []string{`{"id":"web","label":"Web","address":"web.test"}`, `{"id":"db","label":"Db","address":"db.test"}`} {
		if _, err := w.saveCollection("hosts", []byte(host)); err != nil {
			t.Fatal(err)
		}
	}
	f := &folderTest{T: t, a: newNativeApp(w, errNoTerminal), downloads: downloads}
	f.tt = ui.NewTester(f.a.view, 1100, 700)
	t.Cleanup(f.tt.Close)
	f.tt.Frame()
	return f
}

func (f *folderTest) session(id, hostID string) *session {
	s := &session{info: sessionInfo{ID: id, Title: id, Interactive: true}, cancel: func() {},
		reconnect: sessionOptions{HostID: hostID, Protocol: "ssh", Destination: "me@box.test"},
		login:     &sshLogin{done: true}, output: []byte("$ "), offset: 1, done: make(chan struct{})}
	f.a.w.mu.Lock()
	f.a.w.sessions[id] = s
	f.a.w.mu.Unlock()
	return s
}

// open adds the tab of a running session of the host.
func (f *folderTest) open(id, hostID string) *tab {
	f.session(id, hostID)
	t := f.a.registerWithSettings(f.a.w.lookup(id).info, nil)
	f.a.show(id)
	f.tt.Frame()
	return t
}

// picked is a tab that downloaded to a folder chosen for it.
func (f *folderTest) picked(id, hostID string) (*tab, string) {
	t, folder := f.open(id, hostID), f.TempDir()
	f.a.rememberFolder(t, folder, true)
	return t, folder
}

func (f *folderTest) click(label string) {
	f.Helper()
	if err := f.tt.Click(label); err != nil {
		f.Fatalf("click %q: %v (%q)", label, err, f.tt.Texts())
	}
	f.tt.Frame()
	f.tt.Frame()
}

func (f *folderTest) saved(hostID string) string {
	host, ok := f.a.savedHost(hostID)
	if !ok {
		f.Fatalf("no host %s", hostID)
	}
	return host.DownloadFolder
}

func (f *folderTest) check(o string) {
	f.click("Always download to " + o)
}

// suggested is the folder the download question of t offers, and whether it
// says one was passed over.
func (f *folderTest) suggested(t *tab) (string, bool) {
	f.a.confirming.Set(nil)
	f.tt.Frame()
	f.a.offerDownload(t, "/srv/a.txt", "")
	lines := f.a.confirming.Peek().lines
	f.a.confirming.Set(nil)
	f.tt.Frame()
	last := lines[len(lines)-1].text
	if strings.Contains(last, "not there") {
		return lines[len(lines)-2].text, true
	}
	return last, false
}

func TestDownloadFolderOrder(t *testing.T) {
	f := newFolderTest(t)
	tb := f.open("one", "web")
	global, host, own := t.TempDir(), t.TempDir(), t.TempDir()
	gone := filepath.Join(own, "unplugged")
	for i, c := range []struct {
		tab, host, global, want string
		missing                 bool
	}{
		{"", "", "", f.downloads, false},
		{"", "", global, global, false},
		{"", host, global, host, false},
		{own, host, global, own, false},
		{gone, host, global, host, true},
		{"", gone, global, global, true},
		{"", "", gone, f.downloads, true},
	} {
		h, _ := f.a.savedHost("web")
		h.DownloadFolder = c.host
		if err := f.a.saveLibrary("hosts", h); err != nil {
			t.Fatal(err)
		}
		data := f.a.data.Peek()
		data.Settings.DownloadFolder = c.global
		f.a.data.Set(data)
		tb.downloadFolder = c.tab
		if got, missing := f.suggested(tb); got != c.want || missing != c.missing {
			t.Errorf("%d: %q missing %v, want %q %v", i, got, missing, c.want, c.missing)
		}
	}
	if _, err := os.Stat(gone); !os.IsNotExist(err) {
		t.Fatal("a missing folder was made")
	}
}

func TestDownloadFolderRemembered(t *testing.T) {
	f := newFolderTest(t)
	tb := f.open("one", "web")
	other := t.TempDir()
	f.a.pickFolder = func(*mygo.Window, string) ([]string, error) { return []string{other}, nil }
	change := func() {
		t.Helper()
		f.a.offerDownload(tb, "/srv/a.txt", "")
		f.tt.Frame()
		f.click("Change folder…")
		waitFrames(t, f.tt, "picked", func() bool { return !f.a.picking && f.tt.HasText(other) })
	}
	change()
	f.click("Cancel")
	if tb.downloadFolder != "" {
		t.Fatal("remembered without a download")
	}
	change()
	f.click("Download")
	if got, _ := f.suggested(tb); got != other {
		t.Fatalf("suggests %q", got)
	}

	// A reconnect and another window keep it.
	f.a.replaceSession(tb, f.session("two", "web").info)
	b := f.a.openWindow(nil)
	f.a.moveTab(tb, b, nil)
	if b.tab("one") != tb && b.tab("two") != tb || tb.downloadFolder != other {
		t.Fatalf("after reconnect and move: %q", tb.downloadFolder)
	}
}

func TestDownloadFolderDuplicate(t *testing.T) {
	f := newFolderTest(t)
	tb, folder := f.picked("one", "web")
	tb.s.reconnect = sessionOptions{} // a local shell stands for the copy
	// A shell saves its log as it ends: wait, or the test's folder is still
	// written to as it is removed.
	end := func(s *session) {
		s.cancel()
		select {
		case <-s.done:
		case <-time.After(10 * time.Second):
			t.Error("session shutdown did not finish")
		}
	}
	probe, err := f.a.w.createSession(sessionOptions{})
	if err != nil {
		t.Skipf("no local shell: %v", err)
	}
	end(f.a.w.lookup(probe.ID))
	f.a.duplicateSession(tb, false)
	waitFrames(t, f.tt, "the copy", func() bool { return len(f.a.tabs.Peek()) == 2 })
	twin := f.a.tabs.Peek()[1]
	t.Cleanup(func() {
		shell := twin.s
		f.a.closeTab(twin)
		end(shell)
	})
	waitFrames(t, f.tt, "the folder", func() bool { return twin.downloadFolder == folder })
}

func TestCloseRunningSessionOffersFolder(t *testing.T) {
	f := newFolderTest(t)
	tb, folder := f.picked("one", "web")
	f.a.requestClose(tb)
	f.tt.Frame()
	f.click("Cancel")
	if f.a.tab("one") == nil {
		t.Fatal("Cancel closed")
	}
	f.a.requestClose(tb)
	f.tt.Frame()
	f.click("Confirm close") // unchecked
	if f.saved("web") != "" || f.a.tab("one") != nil || f.a.confirming.Peek() != nil {
		t.Fatal("unchecked saved, or asked again")
	}

	tb, folder = f.picked("two", "web")
	f.a.requestClose(tb)
	f.tt.Frame()
	f.check(folder + " for Web")
	f.click("Cancel")
	if f.saved("web") != "" {
		t.Fatal("saved although the close was canceled")
	}
	f.a.requestClose(tb)
	f.tt.Frame()
	f.check(folder + " for Web")
	f.click("Confirm close")
	if f.saved("web") != folder || f.a.tab("two") != nil {
		t.Fatalf("saved %q", f.saved("web"))
	}
}

func TestCloseWithoutQuestionAsksAfter(t *testing.T) {
	for name, closeIt := range map[string]func(f *folderTest, tb *tab){
		"skip confirmation": func(f *folderTest, tb *tab) { tb.skipConfirm = true; f.a.requestClose(tb) },
		"ended": func(f *folderTest, tb *tab) {
			tb.closed.Set(true)
			f.a.requestClose(tb)
		},
		"close now": func(f *folderTest, tb *tab) {
			tb.closed.Set(true)
			f.tt.Frame()
			f.click("Close now")
		},
		"countdown": func(f *folderTest, tb *tab) { f.a.updateAutoClose(tb, time.Now()) },
	} {
		for _, answer := range []string{"Save", "Don't save"} {
			t.Run(name+" "+answer, func(t *testing.T) {
				f := newFolderTest(t)
				tb, folder := f.picked("one", "web")
				closeIt(f, tb)
				f.tt.Frame()
				if f.a.tab("one") != nil || !f.tt.HasText("Always download to this folder?") || !f.tt.HasText(folder) || !f.tt.HasText("Host: Web") {
					t.Fatalf("after closing: %q", f.tt.Texts())
				}
				f.click(answer)
				want := ""
				if answer == "Save" {
					want = folder
				}
				if f.saved("web") != want || f.a.confirming.Peek() != nil || len(f.a.group.unsaved) != 0 {
					t.Fatalf("saved %q", f.saved("web"))
				}
			})
		}
	}
}

func TestDownloadFolderQuestionWaits(t *testing.T) {
	f := newFolderTest(t)
	one, first := f.picked("one", "web")
	two, second := f.picked("two", "db")
	f.a.ask(&confirmRequest{title: "Something else?"})
	f.tt.Frame()
	f.a.closeAndOffer(one)
	f.a.closeAndOffer(two)
	f.tt.Frame()
	if f.a.confirming.Peek().title != "Something else?" {
		t.Fatal("a question was replaced")
	}
	f.click("Cancel")
	if !f.tt.HasText(first) {
		t.Fatalf("not asked after the other question: %q", f.tt.Texts())
	}
	// A question that replaces one asking does not decline it.
	f.a.ask(&confirmRequest{title: "Another?"})
	f.tt.Frame()
	f.tt.Frame()
	f.click("Cancel")
	for _, want := range []string{first, second} {
		if !f.tt.HasText(want) {
			t.Fatalf("%s is not asked about: %q", want, f.tt.Texts())
		}
		f.click("Save")
	}
	if f.saved("web") != first || f.saved("db") != second {
		t.Fatalf("saved %q, %q", f.saved("web"), f.saved("db"))
	}
}

func TestDownloadFolderNotOffered(t *testing.T) {
	f := newFolderTest(t)
	unsaved, _ := f.picked("quick", "")
	same, folder := f.picked("same", "web")
	h, _ := f.a.savedHost("web")
	h.DownloadFolder = folder
	if err := f.a.saveLibrary("hosts", h); err != nil {
		t.Fatal(err)
	}
	gone, _ := f.picked("gone", "deleted")
	if offers := f.a.folderOffers([]*tab{unsaved, same, gone}); len(offers) != 0 {
		t.Fatalf("offers %+v", offers[0])
	}

	// Declined is not asked again in the tab, unless the folder changes.
	tb, _ := f.picked("one", "db")
	f.a.answerFolders(f.a.folderOffers([]*tab{tb}), false)
	if len(f.a.folderOffers([]*tab{tb})) != 0 {
		t.Fatal("asked again")
	}
	f.a.rememberFolder(tb, t.TempDir(), true)
	if len(f.a.folderOffers([]*tab{tb})) != 1 {
		t.Fatal("a new folder is not offered")
	}
}

func TestQuitOffersFolders(t *testing.T) {
	for _, running := range []bool{true, false} {
		for _, checked := range []bool{true, false} {
			t.Run(fmt.Sprint(running, checked), func(t *testing.T) {
				f := newFolderTest(t)
				one, _ := f.picked("one", "web")
				two, last := f.picked("two", "web")
				three, db := f.picked("three", "db")
				for _, tb := range []*tab{one, two, three} {
					tb.closed.Set(!running)
				}
				if !f.a.quitBlocked(false) {
					t.Fatal("did not ask")
				}
				f.tt.Frame()
				for _, text := range []string{"Web:", "Db:", last, db} {
					if !f.tt.HasText(text) {
						t.Fatalf("lacks %q: %q", text, f.tt.Texts())
					}
				}
				if checked {
					f.click("Save the new download folders of 2 hosts")
				}
				f.a.confirming.Peek().onOK()
				wantWeb, wantDb := "", ""
				if checked {
					wantWeb, wantDb = last, db // the one used last
				}
				if f.saved("web") != wantWeb || f.saved("db") != wantDb || !f.a.group.quitOK {
					t.Fatalf("saved %q, %q", f.saved("web"), f.saved("db"))
				}
			})
		}
	}
}

func TestQuitAsksOnlyWithSomethingToSave(t *testing.T) {
	f := newFolderTest(t)
	tb := f.open("one", "web")
	tb.closed.Set(true)
	if f.a.quitBlocked(false) {
		t.Fatal("asked with nothing running and nothing to save")
	}
	f.picked("two", "web")
	if f.a.quitBlocked(true) || f.a.confirming.Peek() != nil || f.a.closeBlocked() || f.saved("web") != "" {
		t.Fatal("asked or saved as the system's session ended")
	}
}

func TestCloseWindowOffersFolder(t *testing.T) {
	f := newFolderTest(t)
	b := f.a.openWindow(nil)
	tt := ui.NewTester(b.view, 1100, 700)
	t.Cleanup(tt.Close)
	tb, folder := f.picked("one", "web")
	tb.closed.Set(true)
	f.a.moveTab(tb, b, nil)
	tt.Frame()
	if !b.closeBlocked() {
		t.Fatal("did not ask")
	}
	tt.Frame()
	if err := tt.Click("Always download to " + folder + " for Web"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if err := tt.Click("Close window"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if f.saved("web") != folder || len(f.a.group.windows) != 1 {
		t.Fatalf("saved %q, %d windows", f.saved("web"), len(f.a.group.windows))
	}
}

func TestHostEditorDownloadFolder(t *testing.T) {
	f := newFolderTest(t)
	chosen := t.TempDir()
	f.a.pickFolder = func(*mygo.Window, string) ([]string, error) { return []string{chosen}, nil }
	edit := func() {
		t.Helper()
		for _, r := range records(f.a.data.Peek(), "hosts") {
			if r["id"] == "web" {
				f.a.editRecord("hosts", r)
			}
		}
		f.tt.Frame()
	}
	save := func() {
		t.Helper()
		f.click("Save")
		waitFrames(t, f.tt, "saved", func() bool { return f.a.editing.Peek() == nil })
	}
	// The row is below the fold of the editor.
	reach := func(label string) {
		t.Helper()
		for range 20 {
			if f.tt.Click(label) == nil {
				f.tt.Frame()
				return
			}
			f.tt.Scroll(ui.Point{X: 550, Y: 350}, 0, 100)
			f.tt.Frame()
		}
		f.click(label)
	}
	edit()
	reach("Choose download folder")
	waitFrames(t, f.tt, "chosen", func() bool { return !f.a.picking && f.tt.HasText(chosen) })
	save()
	if f.saved("web") != chosen {
		t.Fatalf("saved %q", f.saved("web"))
	}
	edit()
	save()
	if f.saved("web") != chosen {
		t.Fatal("editing lost the folder")
	}
	edit()
	reach("Use default")
	save()
	if f.saved("web") != "" {
		t.Fatal("not cleared")
	}
}

func TestQuitFolderSaveFailureCanRetry(t *testing.T) {
	f := newFolderTest(t)
	tb, folder := f.picked("one", "web")
	tb.closed.Set(true)
	if !f.a.quitBlocked(false) {
		t.Fatal("no question")
	}
	f.tt.Frame()
	ask := f.a.confirming.Peek()
	ask.checked.Set(true)
	store := f.a.w.store
	path := filepath.Join(store.Dir(), "data.json")
	if err := os.Rename(path, path+".saved"); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	ask.onOK()
	if f.a.group.quitOK || f.a.notice.Peek() == "" || len(f.a.folderOffers([]*tab{tb})) != 1 {
		t.Fatal("failed save lost the offer")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".saved", path); err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(d *storage.Data) error { d.Hosts[0].Label = "Edited"; return nil }); err != nil {
		t.Fatal(err)
	}
	ask.onOK()
	if !f.a.group.quitOK || f.saved("web") != folder || store.Snapshot().Hosts[0].Label != "Edited" {
		t.Fatal("retry lost edits")
	}
}

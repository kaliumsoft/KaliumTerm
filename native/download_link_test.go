package native

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// linkTest is an app with one connected SSH session, a temporary home with a
// Downloads folder, and an SFTP server for the window a download opens.
type linkTest struct {
	t      *testing.T
	a      *nativeApp
	tab    *tab
	main   *ui.Tester
	home   string
	server *fakeSFTPServer
	remote *fileSession
}

func newLinkTest(t *testing.T, options sessionOptions) *linkTest {
	t.Helper()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	useDownloads(t, filepath.Join(home, "Downloads"))
	if err := os.Mkdir(filepath.Join(home, "Downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}, errNoTerminal)
	l := &linkTest{t: t, a: a, home: home}
	l.tab = &tab{app: a, title: ui.NewSignal("box"), prefs: a.prefs,
		s: &session{reconnect: options, login: &sshLogin{done: true}, output: []byte("$ "), offset: 1}}
	l.remote, l.server = fakeRemote(t)
	// A listing still running when the test ends finds the server closed:
	// connecting again then fails, on a host that does not exist.
	l.remote.w, l.remote.target = a.w, fileTarget{Host: "gone"}
	l.main = ui.NewTester(a.view, 1100, 700)
	t.Cleanup(l.main.Close)
	l.main.Frame()
	return l
}

var linkSession = sessionOptions{Protocol: "ssh", Destination: "me@box.test"}

// click is a Ctrl+click on link in the session's terminal.
func (l *linkTest) click(link string) {
	l.t.Helper()
	if !l.tab.terminalOptions(l.a.prefs, nil).OpenLink(link) {
		l.t.Fatalf("%q opens with the system", link)
	}
	l.main.Frame()
}

// window accepts the question and shows the SFTP window it opens.
func (l *linkTest) window() (*filesWindow, *ui.Tester) {
	l.t.Helper()
	if err := l.main.Click("Download"); err != nil {
		l.t.Fatal(err)
	}
	l.main.Frame()
	if len(l.a.group.files) != 1 {
		l.t.Fatal("no SFTP window")
	}
	v := l.a.group.files[0]
	v.session, v.right.files = l.remote, l.remote
	tt := ui.NewTester(v.view, 1100, 700)
	l.t.Cleanup(tt.Close)
	return v, tt
}

func waitFrames(t *testing.T, tt *ui.Tester, what string, ok func() bool) {
	t.Helper()
	for range 1000 {
		tt.Frame()
		if ok() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out: %s; %q", what, tt.Texts())
}

func TestDownloadLinkAsks(t *testing.T) {
	for _, c := range []struct {
		link string
		asks bool
	}{
		{"/home/me/out/app-linux-amd64", true},
		{"~/x", true},
		{"./x", true},
		{"../x", true},
		{"a/b", true},
		{"name.ext", true},
		{"main.go:12:3", true},
		{"/srv/out/", true},
		{"https://example.com/a", false},
		{"file:///etc/passwd", true},
		{"file:///etc/passwd:3", true},
		{"FILE://web-01/home/me/x#L12", true},
		{"file://localhost/home/me/a%20b?x=1", true},
		{"file:///C:/Windows/System32/calc.exe", false},
		{"file://C:/Windows/calc.exe", false},
		{"file:////server/share/x", false},
		{"file:///a%00b", false},
		{"file:///a%0Ab", false},
		{"file:relative", false},
		{"ms-settings:privacy", false},
		{"javascript:alert(1)", false},
		{"ssh://box.test", false},
		{"https:no-host", false},
		{`C:\Windows\System32\calc.exe`, false},
		{"D:/dev/main.go:4", false},
		{`\\server\share\x.exe`, false},
		{"//server/share/x.exe", false},
		{`src\main.go`, false},
	} {
		l := newLinkTest(t, linkSession)
		if c.link == "https://example.com/a" {
			if l.tab.terminalOptions(l.a.prefs, nil).OpenLink(c.link) {
				t.Errorf("%q not left to the browser", c.link)
			}
		} else {
			l.click(c.link)
		}
		if got := l.a.confirming.Peek() != nil; got != c.asks {
			t.Errorf("%q asks %v, want %v", c.link, got, c.asks)
		}
	}
}

func TestDownloadLinkOnlySSH(t *testing.T) {
	for name, options := range map[string]sessionOptions{
		"local":      {},
		"telnet":     {Protocol: "telnet", Address: "box.test"},
		"serial":     {Protocol: "serial", Address: "/dev/ttyS0"},
		"forwarding": {Protocol: "ssh", Destination: "box.test", RuleID: "r"},
	} {
		l := newLinkTest(t, options)
		l.click("/etc/hosts")
		if l.a.confirming.Peek() != nil {
			t.Errorf("%s asks", name)
		}
	}

	off := newLinkTest(t, linkSession)
	off.tab.prefs.OpenLinks = false
	off.click("/etc/hosts")
	if off.a.confirming.Peek() != nil {
		t.Error("asks with Open links off")
	}

	ended := newLinkTest(t, linkSession)
	ended.tab.s.closed = true
	ended.click("/etc/hosts")
	if ended.a.confirming.Peek() != nil || ended.a.notice.Peek() == "" {
		t.Error("an ended session asks, or says nothing")
	}
}

func TestDownloadLinkQuestion(t *testing.T) {
	l := newLinkTest(t, linkSession)
	long := "/tmp/a\u202egpj.\x1b" + strings.Repeat("x", 2000)
	l.click(long)
	lines := l.a.confirming.Peek().lines
	shown := joinLines(lines)
	if strings.ContainsAny(shown, "\u202e\x1b") || !strings.Contains(shown, `\u202e`) || len(shown) > 600 {
		t.Fatalf("question shows %q", shown)
	}
	if !strings.Contains(shown, "From box\nTo this computer:\n"+filepath.Join(l.home, "Downloads")) {
		t.Fatalf("question shows %q", shown)
	}
	// The long path wraps inside the dialog.
	b, ok := l.main.Find(lines[0].text)
	if !ok || b.W > 460 {
		t.Fatalf("message is %v wide, found %v", b.W, ok)
	}
	if err := l.main.Click("Cancel"); err != nil {
		t.Fatal(err)
	}
	l.main.Frame()
	if l.a.confirming.Peek() != nil || len(l.a.group.files) != 0 {
		t.Fatal("Cancel did something")
	}

	if err := os.Remove(filepath.Join(l.home, "Downloads")); err != nil {
		t.Fatal(err)
	}
	if got, _, err := downloadFolder(""); err != nil || got != l.home {
		t.Fatalf("without Downloads: %q, %v", got, err)
	}
}

func TestDownloadLinkFile(t *testing.T) {
	for name, c := range map[string]struct{ link, cwd, want string }{
		"absolute":            {"/srv/app.bin", "", "srv"},
		"line and column":     {"/srv/app.bin:12:3", "/work", "srv"},
		"home":                {"~/app.bin", "/work", "home"},
		"relative":            {"app.bin", "", "home"},
		"relative to the dir": {"./app.bin", "/work", "work"},
		"another host's dir":  {"app.bin", "/elsewhere", "home"},
	} {
		t.Run(name, func(t *testing.T) {
			l := newLinkTest(t, linkSession)
			l.server.dirs["/srv"], l.server.dirs["/work"] = true, true
			l.server.files["/srv/app.bin"] = []byte("srv")
			l.server.files["/work/app.bin"] = []byte("work")
			l.server.files["/app.bin"] = []byte("home") // the fake's home is /
			l.tab.app.offerDownload(l.tab, c.link, c.cwd)
			l.main.Frame()
			v, tt := l.window()
			to := filepath.Join(l.home, "Downloads")
			waitFrames(t, tt, "download", func() bool {
				return v.result.Peek() != "" && !v.busy.Peek() && v.left.dir == to
			})
			if got, err := os.ReadFile(filepath.Join(to, "app.bin")); string(got) != c.want {
				t.Fatalf("downloaded %q, want %q: %v %s", got, c.want, err, v.result.Peek())
			}
			noPartialFiles(t, to, l.server)
		})
	}
}

func TestDownloadLinkExisting(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/app.bin"] = []byte("new")
	local := filepath.Join(l.home, "Downloads", "app.bin")
	writeFile(t, local, "old", 0o644)
	l.click("/app.bin")
	v, tt := l.window()
	waitFrames(t, tt, "question", func() bool { return v.prompt.Peek() != nil })
	if v.prompt.Peek().title != "File exists" {
		t.Fatalf("asked %+v", v.prompt.Peek())
	}
	if got, _ := os.ReadFile(local); string(got) != "old" {
		t.Fatal("overwritten before the answer")
	}
	if err := tt.Click("Skip"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, tt, "skip", func() bool { return !v.busy.Peek() })
	if got, _ := os.ReadFile(local); string(got) != "old" {
		t.Fatal("overwritten")
	}

	// A second download reuses the window.
	l.server.mu.Lock()
	l.server.files["/more.txt"] = []byte("more")
	l.server.mu.Unlock()
	l.click("/more.txt")
	if err := l.main.Click("Download"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, tt, "second download", func() bool {
		got, _ := os.ReadFile(filepath.Join(l.home, "Downloads", "more.txt"))
		return string(got) == "more"
	})
	if len(l.a.group.files) != 1 {
		t.Fatal("a second window opened")
	}
}

func TestDownloadLinkFolderAndMissing(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.dirs["/srv"] = true
	l.click("/srv/")
	v, tt := l.window()
	waitFrames(t, tt, "folder", func() bool { return v.right.dir == "/srv" })
	if v.busy.Peek() || v.result.Peek() != "" || len(v.jobs) != 0 {
		t.Fatal("a folder was copied")
	}

	l.click("/srv/none.txt:7")
	if err := l.main.Click("Download"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, tt, "error", func() bool { return v.prompt.Peek() != nil })
	if !strings.Contains(joinLines(v.prompt.Peek().lines), "/srv/none.txt") {
		t.Fatalf("error says %q", joinLines(v.prompt.Peek().lines))
	}
}

// accept clicks link and accepts the question.
func (l *linkTest) accept(link string) {
	l.t.Helper()
	l.click(link)
	if err := l.main.Click("Download"); err != nil {
		l.t.Fatal(err)
	}
	l.main.Frame()
}

func TestDownloadLinkFailedLogin(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/a.txt"], l.server.files["/b.txt"] = []byte("a"), []byte("b")
	conn := l.remote.conn
	l.remote.conn = nil // connecting fails, on the host that does not exist
	l.click("/a.txt")
	v, tt := l.window()
	waitFrames(t, tt, "failure", func() bool {
		status := v.right.status.Peek()
		return status != "" && status != "Loading…"
	})

	l.remote.mu.Lock()
	l.remote.conn = conn
	l.remote.mu.Unlock()
	v.right.browse("", "") // Refresh, after the user gave up
	waitFrames(t, tt, "listing", func() bool { return v.right.dir == "/" })
	if v.busy.Peek() || v.result.Peek() != "" || len(v.pending) != 0 {
		t.Fatal("a later listing downloaded")
	}

	// A new click downloads only what it names.
	l.accept("/b.txt")
	to := filepath.Join(l.home, "Downloads")
	waitFrames(t, tt, "download", func() bool { return v.result.Peek() != "" && !v.busy.Peek() })
	if _, err := os.Stat(filepath.Join(to, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("the abandoned file arrived: %v", err)
	}
}

func TestDownloadLinkTwiceWhileWaiting(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/a.txt"], l.server.files["/b.txt"] = []byte("a"), []byte("b")
	l.accept("/a.txt")
	l.accept("/b.txt") // before the window has listed anything
	v := l.a.group.files[0]
	v.session, v.right.files = l.remote, l.remote
	tt := ui.NewTester(v.view, 1100, 700)
	t.Cleanup(tt.Close)
	to := filepath.Join(l.home, "Downloads")
	waitFrames(t, tt, "both", func() bool {
		a, _ := os.ReadFile(filepath.Join(to, "a.txt"))
		b, _ := os.ReadFile(filepath.Join(to, "b.txt"))
		return string(a) == "a" && string(b) == "b" && !v.busy.Peek()
	})
}

func TestDownloadLinkKeepsBrowsedFolder(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.dirs["/srv"], l.server.dirs["/other"] = true, true
	l.server.files["/srv/a.txt"] = []byte("a")
	l.click("/srv/")
	v, tt := l.window()
	waitFrames(t, tt, "folder", func() bool { return v.right.dir == "/srv" })

	to := filepath.Join(l.home, "Downloads")
	l.server.mu.Lock() // the host answers only after the user browsed on
	v.download("/srv/a.txt", "", to)
	v.right.browse("/other", "")
	l.server.mu.Unlock()
	waitFrames(t, tt, "download", func() bool {
		return v.result.Peek() != "" && !v.busy.Peek() && v.right.dir == "/other"
	})
	if got, _ := os.ReadFile(filepath.Join(to, "a.txt")); string(got) != "a" {
		t.Fatalf("downloaded %q", got)
	}
}

func TestDownloadLinkFileURL(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.click("file://web-01/home/me/a%20b%E2%80%AE.txt?q#L3")
	got := joinLines(l.a.confirming.Peek().lines)
	if !strings.HasPrefix(got, "/home/me/a b\\u202e.txt\nFrom box\nThe link names the host web-01;") {
		t.Fatalf("question: %q", got)
	}
	l.a.confirming.Set(nil)
	l.click("file://localhost/home/me/x")
	if got := joinLines(l.a.confirming.Peek().lines); strings.Contains(got, "names the host") {
		t.Fatalf("question: %q", got)
	}
}

func TestDownloadLinkSaysWhyNot(t *testing.T) {
	const why = "Only files in an SSH session can be downloaded."
	for name, options := range map[string]sessionOptions{
		"local":  {},
		"telnet": {Protocol: "telnet", Address: "box.test"},
		"serial": {Protocol: "serial", Address: "/dev/ttyS0"},
	} {
		for link, want := range map[string]string{
			"/etc/hosts": why, "file:///etc/hosts": why,
			"ms-settings:privacy": "", "javascript:alert(1)": "", `C:\x.txt`: "", `\\server\x`: "",
		} {
			l := newLinkTest(t, options)
			l.a.notice.Set("")
			l.click(link)
			if got := l.a.notice.Peek(); got != want || l.a.confirming.Peek() != nil {
				t.Errorf("%s, %q: notice %q", name, link, got)
			}
		}
	}
}

// discardInput is a session's program that takes what is typed and sent.
type discardInput struct{}

func (discardInput) Write(p []byte) (int, error) { return len(p), nil }
func (discardInput) Close() error                { return nil }

// The clicks as the terminal view takes them, in the app's own window.
func TestDownloadLinkClick(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("no terminal library: %v", err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
	sess := &session{info: sessionInfo{ID: "s", Title: "box", Interactive: true}, cancel: func() {},
		reconnect: linkSession, login: &sshLogin{done: true}, done: make(chan struct{}),
		input: discardInput{}} // takes the mouse reports
	w.sessions["s"] = sess
	a := newNativeApp(w, nil)
	tt := ui.NewTester(a.view, 900, 600)
	t.Cleanup(tt.Close)
	a.update(func() {
		a.registerWithSettings(sess.info, nil)
		a.show("s")
	})
	for range 3 {
		tt.Frame()
	}
	tb := a.tab("s")
	if tb == nil || tb.term == nil {
		t.Fatal("no terminal")
	}
	t.Cleanup(func() { _ = tb.term.Close() })
	area, ok := tt.Find("Session output")
	if !ok {
		t.Fatalf("no terminal view: %q", tt.Texts())
	}
	cols, rows := tb.term.Size()
	// The padding of prefs.options; the middle of the cell.
	at := func(col, row int) ui.Point {
		return ui.Point{X: area.X + 8 + (float32(col)+.5)*(area.W-16)/float32(cols),
			Y: area.Y + 6 + (float32(row)+.5)*(area.H-12)/float32(rows)}
	}
	long := "/srv/" + strings.Repeat("a", cols) + "/end.bin"
	hard := "/srv/hard/" + strings.Repeat("b", 10)
	screen := "/home/me/plain.txt\r\n" +
		"- Linux: /home/me/out/app-linux-amd64\r\n" +
		"\x1b]8;;file://web-01/home/me/my%20report.pdf\x1b\\report\x1b]8;;\x1b\\\r\n" +
		long + "\r\n" + // rows 3 and 4
		hard + "\r\ntail/part.bin\r\n"
	click := func(mods ui.Modifiers, col, row int) string {
		t.Helper()
		a.confirming.Set(nil)
		tt.Frame()
		tt.HoldModifiers(mods)
		tt.ClickAt(at(col, row))
		tt.Frame()
		tt.HoldModifiers(0)
		tt.Advance(time.Second) // not a double click
		if q := a.confirming.Peek(); q != nil {
			return q.lines[0].text
		}
		return ""
	}
	for mode, set := range map[string]string{
		"normal":         "",
		"mouse tracking": "\x1b[?1002h\x1b[?1006h",
		"alternate":      "\x1b[?1049h\x1b[?1002h\x1b[?1006h",
	} {
		tb.term.Feed([]byte("\x1bc" + set + "\x1b[H" + screen))
		tt.Frame()
		tt.Frame()
		for _, c := range []struct {
			col, row int
			want     string
		}{
			{8, 0, "/home/me/plain.txt"},
			{20, 1, "/home/me/out/app-linux-amd64"},
			{2, 2, "/home/me/my report.pdf"},
			{2, 3, long},
			{2, 4, long},
		} {
			if got := click(ui.Cmd, c.col, c.row); got != c.want {
				t.Errorf("%s: Ctrl+click at %d,%d asks %q, want %q", mode, c.col, c.row, got, c.want)
			}
		}
		if got := click(0, 8, 0); got != "" {
			t.Errorf("%s: a plain click asks %q", mode, got)
		}
		t.Logf("%s: hard break, first row asks %q, second %q", mode, click(ui.Cmd, 8, 5), click(ui.Cmd, 2, 6))
	}
}

// useDownloads stands for the system's Downloads folder, so that no test
// reaches the real one.
func useDownloads(t *testing.T, folder string) {
	t.Helper()
	mygo.App.SetPath(mygo.PathDownloads, folder)
	t.Cleanup(func() { mygo.App.SetPath(mygo.PathDownloads, "") })
}

func TestDownloadFolderOfTheSystem(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the folder is set through XDG only on Linux")
	}
	home := t.TempDir()
	config := filepath.Join(home, "config")
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", config)
	moved := filepath.Join(home, "Descargas")
	writeFile(t, filepath.Join(config, "user-dirs.dirs"), `XDG_DOWNLOAD_DIR="$HOME/Descargas"`+"\n", 0o644)
	if got, _, err := downloadFolder(""); err != nil || got != home {
		t.Fatalf("missing folder: %q, %v", got, err)
	}
	if err := os.Mkdir(moved, 0o755); err != nil {
		t.Fatal(err)
	}
	if got, missing, err := downloadFolder(""); err != nil || got != moved || missing {
		t.Fatalf("system folder: %q, %v", got, err)
	}
	saved := t.TempDir()
	if got, missing, err := downloadFolder(saved); err != nil || got != saved || missing {
		t.Fatalf("saved folder: %q, %v", got, err)
	}
	if got, missing, err := downloadFolder(filepath.Join(home, "unplugged")); err != nil || got != moved || !missing {
		t.Fatalf("saved folder gone: %q, %v, %v", got, missing, err)
	}
	if _, err := os.Stat(filepath.Join(home, "unplugged")); !os.IsNotExist(err) {
		t.Fatal("the missing folder was made")
	}
}

func (l *linkTest) save(folder string) {
	l.t.Helper()
	data := l.a.data.Peek()
	data.Settings.DownloadFolder = folder
	l.a.data.Set(data)
}

func (l *linkTest) question() string {
	if r := l.a.confirming.Peek(); r != nil {
		return joinLines(r.lines)
	}
	return ""
}

func TestDownloadLinkSavedFolder(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/a.txt"] = []byte("a")
	saved := t.TempDir()
	l.save(saved)
	// A session's own settings do not say where.
	l.tab.override = ui.NewSignal(&storage.Settings{DownloadFolder: t.TempDir()})
	l.click("/a.txt")
	if !strings.HasSuffix(l.question(), "To this computer:\n"+saved) {
		t.Fatalf("question: %q", l.question())
	}
	v, tt := l.window()
	waitFrames(t, tt, "download", func() bool { return v.result.Peek() != "" && !v.busy.Peek() && v.left.dir == saved })
	if got, err := os.ReadFile(filepath.Join(saved, "a.txt")); string(got) != "a" {
		t.Fatalf("downloaded %q, %v", got, err)
	}

	gone := filepath.Join(l.home, "unplugged")
	l.save(gone)
	l.click("/a.txt")
	want := "To this computer:\n" + filepath.Join(l.home, "Downloads") + "\nA download folder chosen before is not there, so this one is used."
	if !strings.HasSuffix(l.question(), want) {
		t.Fatalf("question: %q", l.question())
	}
}

func TestDownloadLinkChangeFolder(t *testing.T) {
	l := newLinkTest(t, linkSession)
	l.server.files["/a.txt"] = []byte("a")
	other := t.TempDir()
	downloads := filepath.Join(l.home, "Downloads")
	answers, asked := make(chan []string), make(chan string, 4)
	l.a.pickFolder = func(_ *mygo.Window, from string) ([]string, error) {
		asked <- from
		return <-answers, nil
	}
	press := func(label string) {
		t.Helper()
		if err := l.main.Click(label); err != nil {
			t.Fatal(err)
		}
		l.main.Frame()
	}
	answer := func(paths ...string) {
		t.Helper()
		answers <- paths
		waitFrames(t, l.main, "picker closed", func() bool { return !l.a.picking })
	}

	l.click("/a.txt")
	press("Change folder…")
	press("Change folder…") // while the picker is open
	if from := <-asked; from != downloads {
		t.Fatalf("picker starts at %q", from)
	}
	answer() // canceled
	if !strings.HasSuffix(l.question(), "\n"+downloads) || len(asked) != 0 {
		t.Fatalf("after Cancel: %q, %d more pickers", l.question(), len(asked))
	}

	// Canceling the question while the picker is open does not bring it back.
	press("Change folder…")
	<-asked
	press("Cancel")
	answer(other)
	if l.a.confirming.Peek() != nil {
		t.Fatal("the question came back")
	}

	l.click("/a.txt")
	press("Change folder…")
	<-asked
	answer(other)
	if !strings.HasSuffix(l.question(), "\n"+other) || !l.main.HasText(other) {
		t.Fatalf("question: %q, shown %q", l.question(), l.main.Texts())
	}
	v, tt := l.window()
	waitFrames(t, tt, "download", func() bool { return v.result.Peek() != "" && !v.busy.Peek() && v.left.dir == other })
	if got, err := os.ReadFile(filepath.Join(other, "a.txt")); string(got) != "a" {
		t.Fatalf("downloaded %q, %v", got, err)
	}

	// The session remembers it, and the settings do not.
	l.click("/a.txt")
	if !strings.HasSuffix(l.question(), "\n"+other) || l.a.data.Peek().Settings.DownloadFolder != "" {
		t.Fatalf("the choice: %q", l.question())
	}
}

func TestDownloadFolderSetting(t *testing.T) {
	l := newLinkTest(t, linkSession)
	chosen := t.TempDir()
	l.a.pickFolder = func(*mygo.Window, string) ([]string, error) { return []string{chosen}, nil }
	l.a.settings.section.Set("Terminal")
	tt := ui.NewTester(l.a.settingsView, 900, 900)
	t.Cleanup(tt.Close)
	tt.Frame()
	downloads := filepath.Join(l.home, "Downloads")
	button := func() bool {
		info, ok := tt.AccessByRole(ui.RoleButton, "Use default")
		if !ok {
			t.Fatal("no Use default")
		}
		return info.Disabled
	}
	if !tt.HasText(downloads) || !button() {
		t.Fatalf("default: %q", tt.Texts())
	}
	stored := func() string { return l.a.w.snapshot().Settings.DownloadFolder }
	if err := tt.Click("Choose download folder"); err != nil {
		t.Fatal(err)
	}
	// The saved folder is posted to the main window.
	waitFrames(t, l.main, "saved", func() bool { return l.a.data.Peek().Settings.DownloadFolder == chosen })
	tt.Frame()
	if stored() != chosen || !tt.HasText(chosen) || button() {
		t.Fatalf("chosen: %q, %q", stored(), tt.Texts())
	}
	if err := tt.Click("Use default"); err != nil {
		t.Fatal(err)
	}
	waitFrames(t, l.main, "reset", func() bool { return l.a.data.Peek().Settings.DownloadFolder == "" })
	tt.Frame()
	if stored() != "" || !tt.HasText(downloads) {
		t.Fatalf("default again: %q, %q", stored(), tt.Texts())
	}
}

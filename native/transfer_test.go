package native

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// fakeRemote is a file session connected to an in-memory server.
func fakeRemote(t *testing.T) (*fileSession, *fakeSFTPServer) {
	t.Helper()
	client, server := startFakeSFTP(t, sftpChunkSize)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	idle := time.NewTimer(time.Hour)
	return &fileSession{ctx: ctx, cancel: cancel, conn: &fileConn{client: client, idle: idle, stop: cancel}}, server
}

func writeFile(t *testing.T, name, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, []byte(content), mode); err != nil {
		t.Fatal(err)
	}
}

// itemsOf returns the entries of dir with these names.
func itemsOf(t *testing.T, files fileSystem, dir string, names ...string) []sftpEntry {
	t.Helper()
	_, entries, err := files.list(dir)
	if err != nil {
		t.Fatal(err)
	}
	var out []sftpEntry
	for _, e := range entries {
		for _, name := range names {
			if e.Name == name {
				out = append(out, e)
			}
		}
	}
	if len(out) != len(names) {
		t.Fatalf("%s holds %+v, want %v", dir, entries, names)
	}
	return out
}

func noPartialFiles(t *testing.T, dir string, server *fakeSFTPServer) {
	t.Helper()
	if left, _ := filepath.Glob(filepath.Join(dir, ".kaliumterm-*")); len(left) != 0 {
		t.Fatalf("partial downloads left: %v", left)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	for name := range server.files {
		if strings.Contains(name, ".part") {
			t.Fatalf("partial upload left: %s", name)
		}
	}
}

func TestUploadWithoutProgress(t *testing.T) {
	remote, server := fakeRemote(t)
	local := filepath.Join(t.TempDir(), "paste.png")
	want := strings.Repeat("image", 20000)
	writeFile(t, local, want, 0o600)
	if err := uploadFrom(remote, local, "/paste.png", 0o600, nil); err != nil {
		t.Fatal(err)
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if string(server.files["/paste.png"]) != want || server.modes["/paste.png"] != 0o600 {
		t.Fatal("image upload content or permissions changed")
	}
}

func TestTransferFolders(t *testing.T) {
	remote, server := fakeRemote(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "src", "a.txt"), "alpha", 0o644)
	writeFile(t, filepath.Join(dir, "src", "deep", "run.sh"), "script", 0o755)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(filepath.Join(dir, "src"), filepath.Join(dir, "src", "loop")); err != nil {
			t.Fatal(err)
		}
	}
	up := &transferJob{kind: transferCopy, from: localFiles{}, to: remote, fromDir: dir, toDir: "/", items: itemsOf(t, localFiles{}, dir, "src")}
	if err := up.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if string(server.files["/src/a.txt"]) != "alpha" || string(server.files["/src/deep/run.sh"]) != "script" || len(server.files) != 2 {
		t.Fatalf("uploaded %v", server.files)
	}
	if runtime.GOOS != "windows" && (server.modes["/src/deep/run.sh"] != 0o755 || up.state.Skipped != 1) {
		t.Fatalf("mode %o, skipped %d", server.modes["/src/deep/run.sh"], up.state.Skipped)
	}

	// Moved back into another folder; the remote link stays, and its folder.
	server.links["/src/link"] = true
	back := t.TempDir()
	down := &transferJob{kind: transferMove, from: remote, to: localFiles{}, fromDir: "/", toDir: back, items: itemsOf(t, remote, "/", "src")}
	if err := down.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(back, "src", "deep", "run.sh")); string(got) != "script" {
		t.Fatalf("downloaded %q", got)
	}
	if len(server.files) != 0 || server.dirs["/src/deep"] || !server.dirs["/src"] || !server.links["/src/link"] {
		t.Fatalf("after the move: files %v, folders %v, links %v", server.files, server.dirs, server.links)
	}

	// Deleting a tree deletes a link in it, not what it leads to.
	outside := filepath.Join(dir, "keep.txt")
	writeFile(t, outside, "keep", 0o644)
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, filepath.Join(back, "src", "outside")); err != nil {
			t.Fatal(err)
		}
	}
	del := &transferJob{kind: transferDelete, from: localFiles{}, fromDir: back, items: itemsOf(t, localFiles{}, back, "src")}
	if err := del.run(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("deleting followed a link")
	}
	if _, err := os.Stat(filepath.Join(back, "src")); !os.IsNotExist(err) {
		t.Fatal("folder not deleted")
	}
}

func TestTransferConflicts(t *testing.T) {
	for name, c := range map[string]struct {
		answer conflictAnswer
		err    error
		asked  int
		want   string
	}{
		"skip":          {answer: conflictAnswer{}, asked: 2, want: "old"},
		"skip all":      {answer: conflictAnswer{all: true}, asked: 1, want: "old"},
		"overwrite":     {answer: conflictAnswer{overwrite: true}, asked: 2, want: "new"},
		"overwrite all": {answer: conflictAnswer{overwrite: true, all: true}, asked: 1, want: "new"},
		"cancel":        {err: context.Canceled, asked: 1, want: "old"},
	} {
		t.Run(name, func(t *testing.T) {
			remote, server := fakeRemote(t)
			dir := t.TempDir()
			for _, file := range []string{"a", "b"} {
				server.files["/"+file], server.modes["/"+file] = []byte("new"), 0o644
				writeFile(t, filepath.Join(dir, file), "old", 0o644)
			}
			asked := 0
			job := &transferJob{kind: transferMove, from: remote, to: localFiles{}, fromDir: "/", toDir: dir, items: itemsOf(t, remote, "/", "a", "b"),
				conflict: func(context.Context, string) (conflictAnswer, error) { asked++; return c.answer, c.err }}
			if err := job.run(t.Context()); !errors.Is(err, c.err) {
				t.Fatal(err)
			}
			got, _ := os.ReadFile(filepath.Join(dir, "b"))
			if asked != c.asked || string(got) != c.want {
				t.Fatalf("asked %d times, file is %q", asked, got)
			}
			if kept := len(server.files) == 2; kept != (c.want == "old") {
				t.Fatalf("sources after the move: %d", len(server.files))
			}
		})
	}
}

func TestTransferCancelKeepsSource(t *testing.T) {
	for _, upload := range []bool{true, false} {
		remote, server := fakeRemote(t)
		dir := t.TempDir()
		big := randomBytes(80 * sftpChunkSize)
		job := &transferJob{kind: transferMove, from: remote, to: localFiles{}, fromDir: "/", toDir: dir}
		if upload {
			writeFile(t, filepath.Join(dir, "big"), string(big), 0o644)
			job = &transferJob{kind: transferMove, from: localFiles{}, to: remote, fromDir: dir, toDir: "/"}
		} else {
			server.files["/big"], server.modes["/big"] = big, 0o644
		}
		job.items = itemsOf(t, job.from, job.fromDir, "big")
		ctx, cancel := context.WithCancel(t.Context())
		job.progress = func(p transferProgress) {
			if p.Bytes > 10*sftpChunkSize {
				cancel()
			}
		}
		if err := job.run(ctx); !errors.Is(err, context.Canceled) {
			t.Fatalf("upload %v: %v", upload, err)
		}
		noPartialFiles(t, dir, server)
		_, there := server.files["/big"]
		_, err := os.Stat(filepath.Join(dir, "big"))
		if there == upload || (err == nil) != upload {
			t.Fatalf("upload %v: remote file %v, local %v", upload, there, err)
		}
	}
}

func TestTransferRefusesUnsafeTargets(t *testing.T) {
	remote, server := fakeRemote(t)
	dir := t.TempDir()
	run := func(item sftpEntry) error {
		return (&transferJob{kind: transferCopy, from: remote, to: localFiles{}, fromDir: "/", toDir: filepath.Join(dir, "in"), items: []sftpEntry{item}}).run(t.Context())
	}
	for _, name := range []string{"../evil", "..", ""} {
		if run(sftpEntry{Name: name}) == nil {
			t.Errorf("accepted the name %q", name)
		}
	}
	// A folder does not replace a file, nor is anything written through a link.
	server.dirs["/x"] = true
	writeFile(t, filepath.Join(dir, "in", "x"), "file", 0o644)
	if run(sftpEntry{Name: "x", IsDir: true, Mode: modeDir}) == nil {
		t.Error("replaced a file with a folder")
	}
	if runtime.GOOS != "windows" {
		if err := os.Symlink(dir, filepath.Join(dir, "in", "y")); err != nil {
			t.Fatal(err)
		}
		server.dirs["/y"] = true
		if run(sftpEntry{Name: "y", IsDir: true, Mode: modeDir}) == nil {
			t.Error("copied through a link")
		}
	}
	if err := renameEntry(localFiles{}, dir, "in", "in"); err == nil && runtime.GOOS == "linux" {
		t.Error("renamed over an existing name")
	}
}

func TestFilesWindow(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}
	a := newNativeApp(w, errNoTerminal)
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	writeFile(t, filepath.Join(dir, "a.txt"), "alpha", 0o644)
	writeFile(t, filepath.Join(dir, "b.txt"), "beta", 0o644)
	writeFile(t, filepath.Join(dir, "sub", "c.txt"), "gamma", 0o644)

	v := a.newFilesWindow(fileTarget{Destination: "box.test"}, "box")
	a.group.files = append(a.group.files, v)
	remote, server := fakeRemote(t)
	v.session, v.right.files = remote, remote
	tt := ui.NewTester(v.view, 1100, 700)
	t.Cleanup(tt.Close)
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 300 {
			tt.Frame()
			if ok() {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("timed out: %s; %q", what, tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	remoteFile := func(name string) string {
		server.mu.Lock()
		defer server.mu.Unlock()
		return string(server.files[name])
	}
	wait("both listings", func() bool { return v.left.dir != "" && v.right.dir == "/" })

	tt.Frame()
	// Folders first: "..", sub, a.txt, b.txt. Insert marks and moves on.
	for _, key := range []ui.Key{ui.KeyDown, ui.KeyInsert, ui.KeyInsert} {
		tt.Key(0, key)
		tt.Frame()
	}
	if v.left.marks.PeekLen() != 2 || v.left.cursor.Peek() != "b.txt" {
		t.Fatalf("marked %v, cursor %q", v.left.marks.PeekKeys(), v.left.cursor.Peek())
	}
	tt.Key(0, ui.KeyUp)
	tt.Frame()
	if v.left.marks.PeekLen() != 2 {
		t.Fatal("moving the cursor cleared the marks")
	}
	tt.Key(0, ui.KeyF5)
	tt.Frame()
	if !tt.HasText("From this computer:") || !tt.HasText(dir) || !tt.HasText("2 items") || !tt.HasText("To box:") {
		t.Fatalf("no copy question: %q", tt.Texts())
	}
	click("Copy")
	wait("copy", func() bool { return !v.busy.Peek() && remoteFile("/sub/c.txt") == "gamma" && len(v.right.entries) == 2 })
	if remoteFile("/a.txt") != "alpha" || remoteFile("/b.txt") != "" {
		t.Fatal("copied the wrong files")
	}

	// Tab goes to the other pane, where F8 deletes the entry at the cursor.
	tt.Advance(time.Second)
	tt.Key(0, ui.KeyTab)
	tt.Frame()
	if v.active.Peek() != v.right {
		t.Fatal("Tab did not switch panes")
	}
	tt.Key(0, ui.KeyDown)
	tt.Key(0, ui.KeyF8)
	tt.Frame()
	tt.Key(0, ui.KeyEnter) // the default button
	wait("delete", func() bool { return !v.busy.Peek() && len(v.right.entries) == 1 })
	if remoteFile("/sub/c.txt") != "" || remoteFile("/a.txt") != "alpha" {
		t.Fatal("deleted the wrong files")
	}

	// The menu of an unmarked entry is for that entry alone.
	v.left.marks.Add("a.txt")
	cell := func(name string) ui.Point {
		t.Helper()
		var at ui.Point
		found := false
		tt.Frame()
		if e, ok := tt.Find(name); ok {
			at, found = e.Center(), true
		}
		if !found {
			t.Fatalf("%s is not shown", name)
		}
		return at
	}
	tt.RightClickAt(cell("b.txt"))
	if menu := strings.Join(tt.Menu(), ","); !strings.Contains(menu, "Copy to box…") || strings.Contains(menu, "Open") {
		t.Fatalf("menu %q", menu)
	}
	if err := tt.ChooseMenuItem("File info"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if v.active.Peek() != v.left || v.left.marks.PeekLen() != 0 || !strings.Contains(strings.Join(tt.Texts(), " "), "Size: 4 B (4 bytes)") {
		t.Fatalf("info: marks %v, %q", v.left.marks.PeekKeys(), tt.Texts())
	}
	click("Close")
	tt.Advance(time.Second)

	// Dragging a marked entry to the other pane takes all marked ones.
	v.left.marks.Add("a.txt")
	v.left.marks.Add("b.txt")
	right := cell("Files on box")
	tt.Drag(cell("b.txt"), right)
	tt.Frame()
	if !tt.HasText("From this computer:") || !tt.HasText(dir) || !tt.HasText("2 items") || !tt.HasText("To box:") {
		t.Fatalf("no question after a drag: %q", tt.Texts())
	}
	click("Cancel")
	tt.Advance(time.Second)
	v.left.marks.Clear()
	tt.Drag(cell("b.txt"), cell("sub/")) // its own pane takes nothing
	tt.Frame()
	if v.prompt.Peek() != nil {
		t.Fatal("dropped on its own pane")
	}

	// Files from another program go to the host, not to this computer.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	writeFile(t, outside, "from outside", 0o644)
	if tt.DropFiles(cell("Files on This computer"), outside) {
		t.Fatal("the local pane took a file")
	}
	if !tt.DropFiles(right, outside) {
		t.Fatal("the host's pane took no file")
	}
	tt.Frame()
	click("Copy")
	wait("dropped file", func() bool { return !v.busy.Peek() && remoteFile("/outside.txt") == "from outside" })

	// A listing overtaken by a later one is not shown.
	v.left.browse(filepath.Join(dir, "sub"), "")
	v.left.browse(dir, "")
	wait("last listing", func() bool { return v.left.status.Peek() == "" })
	if v.left.dir != dir {
		t.Fatalf("shows %s", v.left.dir)
	}

	// Closing asks while a transfer runs; so does quitting.
	v.busy.Set(true)
	v.close()
	tt.Frame()
	if !v.alive || !tt.HasText("Stop the transfers?") || !a.quitBlocked(false) {
		t.Fatal("closed during a transfer without asking")
	}
	click("Close window")
	if v.alive || len(a.group.files) != 0 {
		t.Fatal("window not closed")
	}
}

// TestTransferWithOpenSSH runs the engine against OpenSSH's own SFTP server.
func TestTransferWithOpenSSH(t *testing.T) {
	var server string
	for _, name := range []string{"/usr/lib/openssh/sftp-server", "/usr/libexec/openssh/sftp-server", "/usr/libexec/sftp-server", "/usr/lib/ssh/sftp-server"} {
		if _, err := os.Stat(name); err == nil {
			server = name
		}
	}
	if server == "" {
		t.Skip("OpenSSH's sftp-server is not installed")
	}
	cmd := exec.Command(server)
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { in.Close(); cmd.Wait() })
	client, err := newSFTPClient(sftpWire{out, in})
	if err != nil {
		t.Fatal(err)
	}
	remote := &fileSession{ctx: t.Context(), cancel: func() {}, conn: &fileConn{client: client, idle: time.NewTimer(time.Hour), stop: func() {}}}

	local, far, back := t.TempDir(), t.TempDir(), t.TempDir()
	big := string(randomBytes(100*sftpChunkSize + 7))
	writeFile(t, filepath.Join(local, "tree", "big"), big, 0o644)
	writeFile(t, filepath.Join(local, "tree", "deep", "run.sh"), "script", 0o750)
	writeFile(t, filepath.Join(local, "tree", "empty"), "", 0o600)
	if err := os.Symlink(local, filepath.Join(local, "tree", "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(filepath.Join(local, "tree", "deep"), 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { // for the temporary folders to be removed
		for _, dir := range []string{local, far, back} {
			_ = os.Chmod(filepath.Join(dir, "tree", "deep"), 0o700)
		}
	})
	check := func(dir string) {
		t.Helper()
		for name, want := range map[string]struct {
			content string
			mode    os.FileMode
		}{"big": {big, 0o644}, "deep/run.sh": {"script", 0o750}, "empty": {"", 0o600}} {
			got, err := os.ReadFile(filepath.Join(dir, "tree", name))
			info, statErr := os.Stat(filepath.Join(dir, "tree", name))
			if err != nil || statErr != nil || string(got) != want.content || info.Mode().Perm() != want.mode {
				t.Fatalf("%s: %d bytes, %v, %v", name, len(got), info, err)
			}
		}
		if info, err := os.Stat(filepath.Join(dir, "tree", "deep")); err != nil || info.Mode().Perm() != 0o500 {
			t.Fatalf("folder mode %v, %v", info, err)
		}
	}
	overwrite := func(context.Context, string) (conflictAnswer, error) { return conflictAnswer{overwrite: true}, nil }
	run := func(kind transferKind, from, to fileSystem, fromDir, toDir string) error {
		return (&transferJob{kind: kind, from: from, to: to, fromDir: fromDir, toDir: toDir, conflict: overwrite,
			items: itemsOf(t, from, fromDir, "tree")}).run(t.Context())
	}
	if err := run(transferCopy, localFiles{}, remote, local, far); err != nil {
		t.Fatal(err)
	}
	check(far)
	if err := run(transferCopy, remote, localFiles{}, far, back); err != nil {
		t.Fatal(err)
	}
	check(back)

	// Again over what is there, once the read-only folder can be written.
	if err := os.Chmod(filepath.Join(far, "tree", "deep"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := run(transferCopy, localFiles{}, remote, local, far); err != nil {
		t.Fatal(err)
	}

	// Same file, accessed through both sides, with the current SFTP timestamp.
	for _, upload := range []bool{false, true} {
		var from, to fileSystem = remote, localFiles{}
		if upload {
			from, to = to, from
		}
		dir := filepath.Join(far, "tree")
		writeFile(t, filepath.Join(dir, "big"), big, 0644)
		job := &transferJob{kind: transferMove, from: from, to: to, fromDir: dir, toDir: dir,
			conflict: overwrite, items: itemsOf(t, from, dir, "big")}
		if err := job.run(t.Context()); err == nil || !strings.Contains(err.Error(), "same folder") {
			t.Fatalf("same-file move (upload %v): %v", upload, err)
		}
		if got, _ := os.ReadFile(filepath.Join(dir, "big")); string(got) != big {
			t.Fatal("moving a file onto itself lost it")
		}
	}
	nested := filepath.Join(far, "tree", "inside")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	if err := run(transferCopy, localFiles{}, remote, far, nested); err == nil || !strings.Contains(err.Error(), "same folder") {
		t.Fatalf("copied into a descendant: %v", err)
	}
	if err := run(transferDelete, remote, nil, far, ""); err != nil {
		t.Fatal(err)
	}
	if left, _ := os.ReadDir(far); len(left) != 0 {
		t.Fatalf("left after deleting: %v", left)
	}
}

// filesTest is a shown SFTP window on a fake server, with a temporary home.
func filesTest(t *testing.T, title string, width float32) (*filesWindow, *ui.Tester, *fakeSFTPServer, string) {
	t.Helper()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session), store: store}, errNoTerminal)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	writeFile(t, filepath.Join(home, "report.pdf"), "report", 0o644)
	writeFile(t, filepath.Join(home, "two.txt"), "two", 0o644)
	remote, server := fakeRemote(t)
	server.files["/index.html"] = []byte("page")
	remote.w, remote.target = a.w, fileTarget{Host: "gone"} // no second connection
	v := a.newFilesWindow(fileTarget{Destination: "box.test"}, title)
	v.session, v.right.files = remote, remote
	tt := ui.NewTester(v.view, width, 700)
	t.Cleanup(tt.Close)
	waitFrames(t, tt, "listings", func() bool { return v.left.dir != "" && v.right.dir != "" })
	tt.Frame()
	return v, tt, server, home
}

func TestTransferLabels(t *testing.T) {
	v, tt, _, _ := filesTest(t, "web-01", 1100)
	if !tt.HasText("Server: web-01") || !tt.HasText("This computer") {
		t.Fatalf("headings: %q", tt.Texts())
	}
	for _, c := range []struct {
		pane *filePane
		to   string
	}{{v.left, "web-01"}, {v.right, "this computer"}, {v.left, "web-01"}} {
		if v.active.Peek() != c.pane {
			tt.Key(0, ui.KeyTab)
			tt.Frame()
			tt.Frame()
		}
		for _, label := range []string{"F5 Copy to " + c.to, "F6 Move to " + c.to} {
			if _, ok := tt.Find(label); !ok {
				t.Errorf("no button %q: %q", label, tt.Texts())
			}
		}
		name := "report.pdf"
		if c.pane == v.right {
			name = "index.html"
		}
		at, ok := tt.Find(name)
		if !ok {
			t.Fatalf("%s is not shown", name)
		}
		tt.RightClickAt(at.Center())
		menu := strings.Join(tt.Menu(), ",")
		if !strings.Contains(menu, "Copy to "+c.to+"…") || !strings.Contains(menu, "Move to "+c.to+"…") {
			t.Errorf("menu %q", menu)
		}
		if err := tt.ChooseMenuItem("File info"); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
		if err := tt.Click("Close"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(time.Second)
		c.pane.table.Rows.Focus()
		tt.Frame()
	}
	if got := shortName("a-very-long-server-name.example.internal", 20); got != "a-very-lon….internal" || len([]rune(got)) != 20 {
		t.Errorf("shortened to %q", got)
	}
}

func TestTransferQuestion(t *testing.T) {
	v, tt, _, home := filesTest(t, "www-01", 1100)
	report := filepath.Join(home, "report.pdf")
	one := itemsOf(t, localFiles{}, home, "report.pdf")
	two := itemsOf(t, localFiles{}, home, "report.pdf", "two.txt")
	page := itemsOf(t, v.session, "/", "index.html")
	for name, c := range map[string]struct {
		kind           transferKind
		up             bool
		items          []sftpEntry
		title, message string
	}{
		"copy up": {transferCopy, true, one, "Copy to www-01",
			"From this computer:\n" + report + "\nTo www-01:\n/report.pdf"},
		"copy down": {transferCopy, false, page, "Copy to this computer",
			"From www-01:\n/index.html\nTo this computer:\n" + filepath.Join(home, "index.html")},
		"several": {transferCopy, true, two, "Copy to www-01",
			"From this computer:\n" + home + "\n2 items\nTo www-01:\n/"},
		"move": {transferMove, true, one, "Move to www-01",
			"From this computer:\n" + report + "\nTo www-01:\n/report.pdf\nIt will be deleted from this computer after the copy finishes."},
		"move several": {transferMove, true, two, "Move to www-01",
			"From this computer:\n" + home + "\n2 items\nTo www-01:\n/\nThey will be deleted from this computer after the copy finishes."},
		"move down": {transferMove, false, page, "Move to this computer",
			"From www-01:\n/index.html\nTo this computer:\n" + filepath.Join(home, "index.html") + "\nIt will be deleted from www-01 after the copy finishes."},
	} {
		if c.up {
			v.offer(c.kind, v.left.files, v.left.dir, c.items, v.right)
		} else {
			v.offer(c.kind, v.right.files, v.right.dir, c.items, v.left)
		}
		p := v.prompt.Peek()
		if p == nil || p.title != c.title || joinLines(p.lines) != c.message || p.buttons[0].label != strings.Fields(c.title)[0] {
			t.Errorf("%s: %+v", name, p)
		}
		v.prompt.Set(nil)
		tt.Frame()
	}
}

func TestMoveKeepsSourceWhenCopyIsShort(t *testing.T) {
	remote, server := fakeRemote(t)
	dir := t.TempDir()
	move := func(from, to fileSystem, fromDir, toDir, name string) {
		t.Helper()
		job := &transferJob{kind: transferMove, from: from, to: to, fromDir: fromDir, toDir: toDir, items: itemsOf(t, from, fromDir, name)}
		err := job.run(t.Context())
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "size") {
			t.Fatalf("move of %s: %v", name, err)
		}
	}
	writeFile(t, filepath.Join(dir, "up.txt"), "upload", 0o644)
	server.missize["/up.txt"] = -1 // the host kept less than was sent
	move(localFiles{}, remote, dir, "/", "up.txt")
	if _, err := os.Stat(filepath.Join(dir, "up.txt")); err != nil {
		t.Fatal("the source of the upload was deleted")
	}

	server.mu.Lock()
	server.files["/down.txt"] = []byte("download")
	server.missize["/down.txt"] = 3 // the host sends less than the file's size
	server.mu.Unlock()
	move(remote, localFiles{}, "/", dir, "down.txt")
	if _, err := os.Stat(filepath.Join(dir, "down.txt")); !os.IsNotExist(err) {
		t.Fatal("short move published a partial file")
	}
	server.mu.Lock()
	defer server.mu.Unlock()
	if string(server.files["/down.txt"]) != "download" {
		t.Fatal("the source of the download was deleted")
	}
}

func joinLines(lines []textLine) string {
	var out []string
	for _, l := range lines {
		out = append(out, l.text)
	}
	return strings.Join(out, "\n")
}

// Three words, each over half a line: a sentence puts one on each, a path
// fills the lines, and neither is hyphenated.
func TestMessageLinesWrap(t *testing.T) {
	word := strings.Repeat("n", 20)
	sentence, path := word+" "+word+" "+word, "/"+word+" "+word+" "+word
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(300), s.Direction(s.Vertical)).Children(func() {
			messageLines([]textLine{{text: "one"}, {text: sentence}, {path, true}})
		})
	}, 400, 400)
	t.Cleanup(tt.Close)
	tt.Frame()
	height := func(text string) float32 {
		r, ok := tt.Find(text)
		if !ok {
			t.Fatalf("%q is not shown", text)
		}
		return r.H
	}
	if line := height("one"); height(sentence) < 2.5*line || height(path) > 2.5*line {
		t.Fatalf("line %v, sentence %v, path %v", line, height(sentence), height(path))
	}
}

func TestShortDownloadKeepsDestination(t *testing.T) {
	remote, server := fakeRemote(t)
	server.files["/file"] = []byte("part")
	server.missize["/file"] = 10
	dir := t.TempDir()
	name := filepath.Join(dir, "file")
	writeFile(t, name, "last good copy", 0600)
	job := transferJob{kind: transferCopy, from: remote, to: localFiles{}, fromDir: "/", toDir: dir,
		items: itemsOf(t, remote, "/", "file"), always: &conflictAnswer{overwrite: true}}
	if err := job.run(t.Context()); err == nil {
		t.Fatal("short download succeeded")
	}
	if got, err := os.ReadFile(name); err != nil || string(got) != "last good copy" {
		t.Fatal("lost destination", err)
	}
	noPartialFiles(t, dir, server)
}

func TestTransferStartsBeforeNextFolderScan(t *testing.T) {
	remote, _ := fakeRemote(t)
	dir := t.TempDir()
	writeFile(t, filepath.Join(dir, "first"), "one", 0600)
	writeFile(t, filepath.Join(dir, "later", "file"), "two", 0600)
	job := transferJob{kind: transferCopy, from: localFiles{}, to: remote, fromDir: dir, toDir: "/", items: itemsOf(t, localFiles{}, dir, "first", "later")}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	job.progress = func(p transferProgress) {
		if p.Name == "later" {
			t.Fatal("scanned ahead")
		}
		if p.Files == 1 && p.PendingDirs == 1 {
			cancel()
		}
	}
	if err := job.run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

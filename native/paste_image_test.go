package native

import (
	"path"
	"reflect"
	"strings"
	"testing"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestUploadImagePrivateTemporaryPaths(t *testing.T) {
	files, server := fakeRemote(t)
	want := []byte("pasted image")
	previous := ""
	for range 2 {
		name, err := uploadImage(files, want)
		if err != nil {
			t.Fatal(err)
		}
		dir := path.Dir(name)
		if path.Dir(dir) != "/tmp" || !strings.HasPrefix(path.Base(dir), "kaliumterm-paste-") || path.Ext(name) != ".png" || dir == previous {
			t.Fatalf("temporary image path: %q, previous directory %q", name, previous)
		}
		server.mu.Lock()
		if !reflect.DeepEqual(server.files[name], want) || server.modes[dir] != 0o700 || server.modes[name] != 0o600 {
			t.Errorf("uploaded content or private permissions changed: dir=%o file=%o", server.modes[dir], server.modes[name])
		}
		server.mu.Unlock()
		previous = dir
	}
}

func TestPasteImageDoesNotOpenFiles(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("no terminal library: %v", err)
	}
	for _, engine := range []string{"openssh", "builtin"} {
		t.Run(engine, func(t *testing.T) {
			server := startSSHServer(t, "127.0.0.1", "password")
			host := server.saved("box")
			host.SSHEngine = engine
			w := sshWorkspace(t, map[string]string{"box": "right"}, storage.Data{Hosts: []storage.Host{host}, KnownHosts: []storage.KnownHost{server.known()}})
			sess, output := openTestSession(t, w, "box")
			shellWithoutDialog(t, sess, output)
			a := newNativeApp(w, nil)
			tt := ui.NewTester(a.view, 900, 600)
			t.Cleanup(tt.Close)
			var tb *tab
			a.update(func() {
				tb = a.registerWithSettings(sess.info, nil)
				a.show(sess.info.ID)
			})
			t.Cleanup(func() { _ = tb.term.Close() })
			tt.Frame()
			a.update(func() { a.pasteImage(tb, []byte("png")) })
			waitFrames(t, tt, "pasted image path", func() bool {
				_, typed := server.log()
				return strings.Contains(typed, "'/tmp/kaliumterm-paste-") && strings.Contains(typed, ".png'")
			})
			if len(a.group.files) != 0 || a.notice.Peek() != "" {
				t.Fatalf("image paste opened Files or failed: windows=%d notice=%q", len(a.group.files), a.notice.Peek())
			}
		})
	}
}

func TestClipboardPNG(t *testing.T) {
	want := []byte("png")
	d := transfer.New(
		transfer.NewItem(transfer.Bytes(transfer.Text, []byte("text"))),
		transfer.NewItem(transfer.Bytes(transfer.PNG, want)),
	)
	got, ok, err := clipboardPNG(d)
	if err != nil || !ok || !reflect.DeepEqual(got, want) {
		t.Fatalf("clipboardPNG() = %q, %t, %v", got, ok, err)
	}
	if _, ok, err := clipboardPNG(transfer.TextData("text")); ok || err != nil {
		t.Fatalf("text clipboard = %t, %v", ok, err)
	}
}

func TestShellQuotePath(t *testing.T) {
	for _, test := range []struct{ name, shell, want string }{
		{"/tmp/a b.png", "bash", "'/tmp/a b.png'"},
		{"/tmp/a'b.png", "bash", "'/tmp/a'\\''b.png'"},
		{`C:\Users\me\a b.png`, "pwsh.exe", `'C:\Users\me\a b.png'`},
	} {
		if got := shellQuotePath(test.name, test.shell); got != test.want {
			t.Errorf("shellQuotePath(%q, %q) = %q, want %q", test.name, test.shell, got, test.want)
		}
	}
}

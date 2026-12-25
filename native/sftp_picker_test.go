package native

import (
	"context"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestSFTPPicker(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's context is over, so the files dialog starts no ssh.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	for _, host := range []string{
		`{"label":"Web","address":"web.test","username":"deploy","protocol":"Ssh"}`,
		`{"label":"Db","address":"db.test"}`,
		`{"label":"Switch","address":"switch.test","protocol":"Telnet"}`,
	} {
		if _, err := w.saveCollection("hosts", []byte(host)); err != nil {
			t.Fatal(err)
		}
	}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	tt.Frame()
	click("SFTP")
	if !tt.HasText("Web") || !tt.HasText("deploy@web.test") || !tt.HasText("Db") {
		t.Fatal("saved SSH hosts are not listed")
	}
	if tt.HasText("Browse Switch") {
		t.Fatal("a Telnet host is listed for SFTP")
	}

	// The search narrows the list.
	a.update(func() { a.sftp.filter.Set("web") })
	tt.Frame()
	if !tt.HasText("Browse Web") || tt.HasText("Browse Db") {
		t.Fatal("search did not filter")
	}

	click("Browse Web")
	if len(a.group.files) != 1 {
		t.Fatal("no files window opened")
	}
	req := a.group.files[0]
	if a.sftp.open.Peek() || req.title != "Web" || req.target.Host == "" {
		t.Fatalf("browse saved host: %+v", req)
	}
	req.close()
	tt.Advance(time.Second)
	tt.Frame()

	// Quick connect: an empty destination is refused, a typed one browses.
	click("SFTP")
	click("Quick connect")
	click("Quick connect with SFTP")
	if a.sftp.problem.Peek() == "" || len(a.group.files) != 0 {
		t.Fatal("empty quick connect was not refused")
	}
	type_ := func(label, text string) {
		t.Helper()
		if err := tt.Focus(label); err != nil {
			t.Fatal(err)
		}
		tt.Type(text)
		tt.Frame()
	}
	type_("Port", "2222")
	type_("SFTP destination", "me@box.test")
	tt.Key(0, ui.KeyEnter)
	tt.Frame()
	if len(a.group.files) != 1 || a.group.files[0].target != (fileTarget{Destination: "me@box.test", Port: 2222}) {
		t.Fatalf("quick connect: %+v, problem %q, dest %q, open %v", a.group.files, a.sftp.problem.Peek(), a.sftp.destination.Peek(), a.sftp.open.Peek())
	}
	a.group.files[0].close()
}

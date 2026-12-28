package storage

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestStoreRustCompatibility(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")
	fixture := `{
		"hosts":[{"id":"h1","label":"Warehouse","address":"warehouse.test","group":"Ops","key_id":"key1"},
			{"id":"h2","protocol":"Telnet","address":"console.test","port":23,"group":"Ops","latin1":true}],
		"identities":[{"id":"i1","label":"Identity","username":"user","key_id":"key1"}],
		"keys":[{"id":"key1","label":"Key","kind":"ssh-ed25519","public":"ssh-ed25519 TEST"}],
		"snippets":[{"id":"s1","name":"Date","script":"date","package":"System"}],
		"rules":[{"id":"r1","label":"SSH","host_id":"h1","kind":"Dynamic","bind_port":1080}],
		"known_hosts":[{"host":"warehouse.test","port":22,"key":"ssh-ed25519 TEST"}],
		"logs":[{"id":"l1","title":"Warehouse","target":"warehouse.test","result":"Closed"}],
		"settings":{"cursor_blink":false,"serial":{"path":"COM3","baud":115200}}
	}`
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	before := store.Snapshot()
	host, found := store.Host("h1")
	if !found || host.Protocol != ProtocolSSH || host.Port != 22 || host.Title() != "Warehouse" || *host.KeyID != "key1" {
		t.Fatalf("unexpected host: %+v", host)
	}
	if groups := before.Groups(); !reflect.DeepEqual(groups, []string{"Ops"}) {
		t.Fatalf("unexpected groups: %v", groups)
	}
	if before.Settings.CursorBlink || !before.Settings.RightClickPaste || before.Settings.Serial.DataBits != 8 || before.Settings.Serial.Baud != 115200 {
		t.Fatalf("unexpected settings: %+v", before.Settings)
	}
	*host.KeyID = "changed"
	*before.Identities[0].KeyID = "changed"
	intended := store.Snapshot()
	if *intended.Hosts[0].KeyID != "key1" || *intended.Identities[0].KeyID != "key1" {
		t.Fatal("snapshot mutation escaped")
	}
	intentionalErr := errors.New("stop")
	if err := store.Update(func(data *Data) error {
		data.Hosts = nil
		return intentionalErr
	}); !errors.Is(err, intentionalErr) {
		t.Fatalf("unexpected update error: %v", err)
	}
	if err := store.Update(func(data *Data) error {
		data.Identities = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	intended.Identities = []Identity{}
	if got := reopened.Snapshot(); !reflect.DeepEqual(got, intended) {
		t.Fatalf("reopened store differs: %+v", got)
	}
}

func TestStoreRefusesCorruptData(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "data.json")
	const corrupt = `{"hosts": [`
	if err := os.WriteFile(path, []byte(corrupt), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := OpenStore(dir); err == nil {
		t.Fatal("opened corrupt store")
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != corrupt {
		t.Fatalf("unreadable store changed: %q, %v", raw, err)
	}
}

func TestStoreSSHConfigAndQuickConnect(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	config := "Host *\n User ignored\nHost web\n HostName 10.1.1.2\n Port=2200\n User me\nMatch host other\n HostName ignored\n"
	for _, expected := range []int{1, 0} {
		added, _, err := store.ImportSSHConfig(config, false)
		if err != nil || added != expected {
			t.Fatalf("imported %d, want %d: %v", added, expected, err)
		}
	}
	host := store.Snapshot().Hosts[0]
	if host.Title() != "web" || host.Address != "10.1.1.2" || host.Username != "me" || host.Port != 2200 {
		t.Fatalf("unexpected imported host: %+v", host)
	}
}

func TestStoreKeyPathAndSessionLogLimit(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	id := NewRecordID()
	const fake = "fixture key data"
	if err := store.WriteKey(id, []byte(fake)); err != nil {
		t.Fatal(err)
	}
	path, err := store.KeyPath(id)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != fake {
		t.Fatalf("unexpected key fixture: %v", err)
	}
	for _, bad := range []string{"../data.json", "CON", "C:\\Windows\\anything", strings.Repeat("x", 32)} {
		if _, err := store.KeyPath(bad); err == nil {
			t.Errorf("accepted key ID %q", bad)
		}
	}
	if err := store.Update(func(data *Data) error {
		data.Logs = make([]LogEntry, MaxSessionLogs)
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddLog(LogEntry{Title: "Recent"}, false); err != nil {
		t.Fatal(err)
	}
	logs := store.Snapshot().Logs
	if len(logs) != MaxSessionLogs || logs[0].Title != "Recent" || logs[0].ID == "" {
		t.Fatal("log was not prepended and capped")
	}
}

func TestMoveLegacyStoreDir(t *testing.T) {
	for _, name := range []string{"kyroterm", "kryoterm"} {
		t.Run(name, func(t *testing.T) { testMoveLegacyStoreDir(t, name) })
	}
}

func TestMoveLegacyStoreDirPrefersKyroTerm(t *testing.T) {
	base := t.TempDir()
	for _, name := range []string{"kyroterm", "kryoterm"} {
		if err := os.MkdirAll(filepath.Join(base, name, name), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	dir := filepath.Join(base, "kaliumterm")
	if err := moveLegacyStoreDir(dir); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{filepath.Join(dir, "kyroterm"), filepath.Join(base, "kryoterm", "kryoterm")} {
		if _, err := os.Stat(path); err != nil {
			t.Error(err)
		}
	}
}

func testMoveLegacyStoreDir(t *testing.T, name string) {
	base := t.TempDir()
	legacy, dir := filepath.Join(base, name), filepath.Join(base, "kaliumterm")
	if err := moveLegacyStoreDir(dir); err != nil {
		t.Fatalf("move with no legacy folder: %v", err)
	}
	// An empty new folder, for example from an earlier run, must not hide the old data.
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(legacy, "keys"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(legacy, "data.json"), []byte(`{"hosts":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := moveLegacyStoreDir(dir); err != nil {
		t.Fatalf("move legacy folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "data.json")); err != nil {
		t.Fatalf("data not moved: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "keys")); err != nil {
		t.Fatalf("keys folder not moved: %v", err)
	}
	if _, err := os.Stat(legacy); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("legacy folder left behind: %v", err)
	}
	// Once the new folder holds data, a legacy folder is left alone.
	if err := os.Mkdir(legacy, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := moveLegacyStoreDir(dir); err != nil {
		t.Fatalf("second move: %v", err)
	}
	if _, err := os.Stat(legacy); err != nil {
		t.Fatalf("legacy folder touched after the move: %v", err)
	}
}

func TestStoreKeepsAnotherProcessSave(t *testing.T) {
	dir := t.TempDir()
	first, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	second, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := first.Update(func(data *Data) error {
		data.Hosts = append(data.Hosts, Host{ID: "a", Label: "A", Address: "a.example", Protocol: ProtocolSSH, Port: 22})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if got := second.Snapshot().Hosts; len(got) != 1 {
		t.Fatalf("the other window does not show the saved host: %+v", got)
	}
	if err := second.AddLog(LogEntry{Title: "B"}, false); err != nil {
		t.Fatal(err)
	}
	reopened, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := reopened.Snapshot(); len(got.Hosts) != 1 || len(got.Logs) != 1 {
		t.Fatalf("hosts %d, logs %d: one window's save was lost", len(got.Hosts), len(got.Logs))
	}
}

func TestDropReferences(t *testing.T) {
	gone, kept := "gone", "kept"
	data := Data{
		Hosts:      []Host{{ID: "h", KeyID: &gone, IdentityID: &gone, JumpID: &kept}},
		Identities: []Identity{{ID: "i", KeyID: &gone}},
		Rules:      []Rule{{ID: "r1", HostID: gone}, {ID: "r2", HostID: kept}},
	}
	data.DropReferences(gone)
	h := data.Hosts[0]
	if h.KeyID != nil || h.IdentityID != nil || h.JumpID == nil || data.Identities[0].KeyID != nil ||
		len(data.Rules) != 1 || data.Rules[0].ID != "r2" {
		t.Fatalf("references left: %+v", data)
	}
}

func TestParseSSHConfigInlineComments(t *testing.T) {
	hosts, _ := ParseSSHConfig("Host lab # test box\n\tHostName lab.example.com # prod\n\tUser bob\t# me\n\tPort 2222 # ssh\nHost two\n\tUser \"ops #2\" # quoted\n")
	if len(hosts) != 2 || hosts[1].Username != "ops #2" {
		t.Fatalf("hosts %+v", hosts)
	}
	if h := hosts[0]; h.Label != "lab" || h.Address != "lab.example.com" || h.Username != "bob" || h.Port != 2222 {
		t.Fatalf("host %+v", h)
	}
}

func TestFailedRetriesShareOneLogEntry(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for i, try := range []struct {
		title  string
		failed bool
	}{{"box", false}, {"box", false}, {"box", true}, {"box", true}, {"other", true}} {
		if err := store.AddLog(LogEntry{Title: try.title, Result: "exit status 255", Ended: strconv.Itoa(i + 1)}, try.failed); err != nil {
			t.Fatal(err)
		}
	}
	if logs := store.Snapshot().Logs; len(logs) != 4 || logs[1].Ended != "4" {
		t.Fatalf("logs %+v", logs)
	}
}

func TestFailedRetriesOfTwoHostsKeepTheLog(t *testing.T) {
	store, err := OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	add := func(title string, failed bool) {
		t.Helper()
		if err := store.AddLog(LogEntry{Title: title, Target: title, Result: "exit status 255"}, failed); err != nil {
			t.Fatal(err)
		}
	}
	add("earlier", false)
	for range 5 {
		add("a", true)
		add("b", true)
	}
	if logs := store.Snapshot().Logs; len(logs) != 3 {
		t.Fatalf("%d entries, want 3: %+v", len(logs), logs)
	}
	// A session in between ends the outage: the next one is a new entry.
	add("a", false)
	add("a", true)
	if logs := store.Snapshot().Logs; len(logs) != 5 {
		t.Fatalf("%d entries, want 5: %+v", len(logs), logs)
	}
}

func TestImportSSHConfigKeepsOtherSettings(t *testing.T) {
	const config = "Host prod\n HostName 10.0.0.5\n ProxyJump bastion\nHost plain\n HostName 10.0.0.6\n"
	for own, want := range map[bool]string{true: "prod", false: "10.0.0.5"} {
		store, err := OpenStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, partial, err := store.ImportSSHConfig(config, own)
		hosts := store.Snapshot().Hosts
		if err != nil || hosts[0].Address != want || hosts[1].Address != "10.0.0.6" || (len(partial) == 1) == own {
			t.Errorf("own %v: %+v, %v, %v", own, hosts, partial, err)
		}
	}
}

func TestImportSSHConfigKeepsSharedSettings(t *testing.T) {
	const config = "Host web1\n HostName 10.0.0.1\nHost db1\n HostName 10.0.0.2\nHost web* !web2\n User deploy\n Port 2222\n ProxyJump bastion\nHost web2\n HostName 10.0.0.3\n"
	for own, want := range map[bool]Host{true: {Address: "web1"}, false: {Address: "10.0.0.1", Port: 22}} {
		store, err := OpenStore(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		_, partial, err := store.ImportSSHConfig(config, own)
		hosts := store.Snapshot().Hosts
		if err != nil || hosts[0].Address != want.Address || hosts[0].Port != want.Port {
			t.Errorf("own %v: %+v, %v", own, hosts[0], err)
		}
		if hosts[1].Address != "10.0.0.2" || hosts[2].Address != "10.0.0.3" || hosts[1].Port != 22 {
			t.Errorf("own %v: changed hosts the block is not for: %+v", own, hosts[1:])
		}
		if !own && (len(partial) != 1 || partial[0] != "web1") {
			t.Errorf("partial %v", partial)
		}
	}
	for _, config := range []string{"Port 2222\nHost a\n HostName b\n", "Host a\n HostName b\nMatch user x\n Port 2222\n"} {
		if _, incomplete := ParseSSHConfig(config); !incomplete["a"] {
			t.Errorf("complete despite the shared port: %q", config)
		}
	}
}

func TestLegacyMigrationKeepsFileAtDestination(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "kaliumterm")
	if err := os.WriteFile(dir, []byte("mine"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(base, "kryoterm"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := moveLegacyStoreDir(dir); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(dir); err != nil || string(raw) != "mine" {
		t.Fatalf("file removed or replaced: %q, %v", raw, err)
	}
}

func TestDownloadFolderSetting(t *testing.T) {
	var old Settings
	if err := json.Unmarshal([]byte(`{"font_size":16}`), &old); err != nil || old.DownloadFolder != "" || !old.OpenLinks {
		t.Fatalf("old settings: %+v, %v", old, err)
	}
	dir := t.TempDir()
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(d *Data) error { d.Settings.DownloadFolder = dir; return nil }); err != nil {
		t.Fatal(err)
	}
	again, err := OpenStore(dir)
	if err != nil || again.Snapshot().Settings.DownloadFolder != dir {
		t.Fatalf("reopened: %v", err)
	}
}

func TestHostDownloadFolder(t *testing.T) {
	var old Host
	if err := json.Unmarshal([]byte(`{"address":"web.test"}`), &old); err != nil || old.DownloadFolder != "" {
		t.Fatalf("old host: %+v, %v", old, err)
	}
	raw, err := json.Marshal(old)
	if err != nil || strings.Contains(string(raw), "download_folder") {
		t.Fatalf("an unset folder is written: %s, %v", raw, err)
	}
	old.DownloadFolder = "/srv/in"
	var again Host
	raw, _ = json.Marshal(cloneHost(old))
	if err := json.Unmarshal(raw, &again); err != nil || again.DownloadFolder != "/srv/in" {
		t.Fatalf("round trip: %s, %v", raw, err)
	}
}

func TestConcurrentStoreWriters(t *testing.T) {
	dir := t.TempDir()
	const writers = 8
	start := make(chan struct{})
	done := make(chan error, writers)
	for i := range writers {
		store, err := OpenStore(dir)
		if err != nil {
			t.Fatal(err)
		}
		go func() {
			<-start
			done <- store.AddLog(LogEntry{Title: strconv.Itoa(i)}, false)
		}()
	}
	close(start)
	for range writers {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	store, err := OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got := len(store.Snapshot().Logs); got != writers {
		t.Fatalf("kept %d of %d writes", got, writers)
	}
}

func TestKeyRollbackOnMetadataFailure(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "key")
	failure := errors.New("metadata write failed")
	for _, existing := range []bool{false, true} {
		if existing {
			if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		err := replaceKeyFile(path, []byte("new"), func(replacing bool) error {
			if got, err := os.ReadFile(path); err != nil || string(got) != "new" || replacing != existing {
				t.Fatal("replacement missing")
			}
			return failure
		})
		if !errors.Is(err, failure) {
			t.Fatal(err)
		}
		got, err := os.ReadFile(path)
		if existing && (err != nil || string(got) != "old") || !existing && !errors.Is(err, os.ErrNotExist) {
			t.Fatal("rollback failed", err)
		}
	}
}

package native

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"golang.org/x/text/encoding/charmap"

	"kaliumterm/putty"
	"kaliumterm/storage"
)

func TestSavedConnectionAndForward(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	err = store.Update(func(data *storage.Data) error {
		data.Hosts = append(data.Hosts, storage.Host{ID: "server", Protocol: storage.ProtocolSSH, Address: "example.test", Port: 2222, Username: "user"})
		data.Rules = append(data.Rules, storage.Rule{ID: "forward", Kind: "Local", HostID: "server", BindPort: 8010, DestHost: "::1", DestPort: 80})
		data.KnownHosts = append(data.KnownHosts, storage.KnownHost{Host: "example.test", Port: 2222})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	options := sessionOptions{RuleID: "forward"}
	if err := w.prepareSession(&options); err != nil {
		t.Fatal(err)
	}
	if options.Destination != "user@example.test" || !options.hasPinnedHost() {
		t.Fatalf("unexpected connection target: %+v", options)
	}
	program, args, err := options.command()
	if err != nil || program != "ssh" || !strings.Contains(strings.Join(args, " "), "-L 127.0.0.1:8010:[::1]:80") {
		t.Fatalf("unexpected forwarding invocation: %s %v %v", program, args, err)
	}
	if !strings.Contains(strings.Join(args, " "), "BatchMode=yes") {
		t.Fatalf("a forward may not prompt: %v", args)
	}
	if _, args, _ := (sessionOptions{Destination: "box.test"}).command(); !strings.Contains(strings.Join(args, " "), "BatchMode=no") {
		t.Fatalf("a terminal session cannot ask for a password: %v", args)
	}
	invalid := storage.Rule{Kind: "Dynamic", BindAddress: "bad host", BindPort: 8010}
	if args, err := forwardingArgs(invalid); err == nil {
		t.Fatalf("accepted invalid bind: %v", args)
	}
}

func TestLibraryHostRoundTrip(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	data, err := w.saveCollection("hosts", []byte(`{"protocol":"Telnet","address":"example.test","label":"Test","port":23}`))
	if err != nil || len(data.Hosts) != 1 {
		t.Fatalf("create failed: %v", err)
	}
	if stored, ok := store.Host(data.Hosts[0].ID); !ok || !reflect.DeepEqual(stored, data.Hosts[0]) {
		t.Fatalf("saved host differs from the returned one: %+v", stored)
	}
	if _, _, err := w.editCollection(true, "hosts", data.Hosts[0].ID, nil); err != nil || len(store.Snapshot().Hosts) != 0 {
		t.Fatalf("delete failed: %v", err)
	}
}

func TestSaved3270Host(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	var fields []editorField
	for _, spec := range collectionByKey("hosts").fields {
		f := newEditorField(&editorRequest{}, spec)
		switch spec.key {
		case "protocol":
			if !slices.Contains(spec.options, "3270") {
				t.Fatal("3270 missing from host protocols")
			}
			f.text.Set("3270")
		case "forward_id":
			f.text.Set("tk5")
		case "start_tls":
			f.checked.Set(true)
		case "address":
			f.text.Set("localhost")
		case "model":
			f.text.Set("5")
		case "code_page":
			f.text.Set("1047")
		case "lu_names":
			f.text.Set("LU1, LU2")
		case "tn3270_term_type":
			f.text.Set("IBM-3279-5-E")
		case "typeahead", "null_space", "disable_tn3270e":
			f.checked.Set(true)
		case "port":
			if spec.shown("3270") {
				if f.text.Peek() != "992" {
					t.Fatal("expected TLS port by default")
				}
				f.text.Set("3270")
			}
		}
		fields = append(fields, f)
	}
	host, err := readEditor(nil, fields)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	data, err := w.saveCollection("hosts", raw)
	if err != nil {
		t.Fatal(err)
	}
	options := sessionOptions{HostID: data.Hosts[0].ID}
	if err := w.prepareSession(&options); err != nil || options.Protocol != "3270" || options.Address != "localhost" || options.Port != 3270 || options.ForwardID != "tk5" || !options.StartTLS {
		t.Fatalf("3270 host: %v %+v", err, options)
	}
	cfg, err := options.mainframeConfig("localhost:3270")
	if err != nil || cfg.Model != 5 || cfg.CodePage != charmap.CodePage1047 || cfg.CCSID != 0 ||
		!slices.Equal(cfg.LUNames, []string{"LU1", "LU2"}) || cfg.TerminalType != "IBM-3279-5-E" ||
		!cfg.Typeahead || !cfg.NullSpace || !cfg.DisableTN3270E || !cfg.StartTLS || cfg.TLS == nil {
		t.Fatalf("3270 config: %v %+v", err, cfg)
	}
	options.mainframe.CodePage = "930"
	if cfg, err = options.mainframeConfig("localhost:3270"); err != nil || cfg.CCSID != 930 || cfg.CodePage != nil {
		t.Fatalf("DBCS config: %v %+v", err, cfg)
	}
}

func TestSavedSerialAndLocalHosts(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	data, err := w.saveCollection("hosts", []byte(`{"protocol":"Serial","address":"COM3","baud":115200}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.saveCollection("hosts", []byte(`{"protocol":"Local","shell":"pwsh.exe","label":"PowerShell"}`)); err != nil {
		t.Fatal(err)
	}
	hosts := store.Snapshot().Hosts
	serial := sessionOptions{HostID: data.Hosts[0].ID}
	if err := w.prepareSession(&serial); err != nil || serial.serial.Device != "COM3" || serial.serial.Baud != 115200 {
		t.Fatalf("serial host: %v %+v", err, serial.serial)
	}
	local := sessionOptions{HostID: hosts[1].ID}
	if err := w.prepareSession(&local); err != nil || local.Protocol != "" || local.Destination != "" || local.localShell != "pwsh.exe" || local.title != "PowerShell" {
		t.Fatalf("local host: %v %+v", err, local)
	}
}

func TestEditorSavesShownFieldsOnly(t *testing.T) {
	fields := []editorField{
		{spec: choice("protocol", "Protocol", storage.ProtocolSerial), text: ui.NewSignal(storage.ProtocolSerial)},
		{spec: forProtocols(field("address", "Address"), storage.ProtocolSSH), text: ui.NewSignal("host.test")},
		{spec: forProtocols(field("address", "Device"), storage.ProtocolSerial), text: ui.NewSignal("COM3")},
	}
	got, err := readEditor(record{}, fields)
	if err != nil || got["address"] != "COM3" {
		t.Fatalf("got %v %v", got, err)
	}
}

func TestGenerateEd25519Key(t *testing.T) {
	entry, encoded, err := generateKey("Ed25519", "test fixture")
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := putty.DecodeKey(encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(entry.Public, "ssh-ed25519 ") || !strings.HasPrefix(parsed.Public, "ssh-ed25519 ") {
		t.Fatalf("unexpected public key type")
	}
}

// TestSuggestInput checks the group field: a click lists every group,
// choosing one sets it, and a new group typed stays as the field is left.
func TestSuggestInput(t *testing.T) {
	group := ui.NewSignal("")
	tt := ui.NewTester(func() {
		ui.Column().Children(func() {
			suggestInput(group, func() []string { return []string{"Prod", "Staging", "Lab"} }).Label("Group")
			ui.Button("Elsewhere")
		})
	}, 400, 400)
	tt.Click("Group")
	if !tt.HasText("Prod") || !tt.HasText("Lab") {
		t.Fatalf("a click shows %q", tt.Texts())
	}
	tt.Click("Staging")
	if group.Peek() != "Staging" {
		t.Fatalf("chose %q", group.Peek())
	}
	tt.Focus("Group")
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("pro")
	if !tt.HasText("Prod") || tt.HasText("Lab") {
		t.Fatalf("typing pro shows %q", tt.Texts())
	}
	tt.Key(ui.Cmd, ui.KeyA)
	tt.Type("Customers")
	tt.Click("Elsewhere")
	if group.Peek() != "Customers" {
		t.Fatalf("a new group typed became %q", group.Peek())
	}
}

func TestAskpassIDs(t *testing.T) {
	key := `C:\keys\box`
	for _, c := range []struct {
		prompt, destination string
		want                []string
	}{
		{"bob@box.test's password: ", "bob@box.test", []string{"host", "identity"}},
		{"BOB@Box.Test's password:", "bob@box.test", []string{"host", "identity"}},
		{"bob@box.test's password:", "box.test", []string{"host", "identity"}},
		{"bob@::1's password:", "bob@[::1]", []string{"host", "identity"}},
		{"eve@box.test's password:", "bob@box.test", nil},
		{"bob@jump.test's password:", "bob@box.test", nil},
		{"Enter passphrase for key '" + key + "':", "bob@box.test", []string{"key"}},
		{`Enter passphrase for key 'C:\keys\other':`, "bob@box.test", nil},
		{"(bob@box.test) Password: ", "bob@box.test", []string{"host", "identity"}},
		{"(bob@box.test) Password for bob@box.test:", "bob@box.test", []string{"host", "identity"}},
		{"(bob@box.test) One-time password:", "bob@box.test", nil},
		{"(eve@jump.test) bob@box.test's password:", "bob@box.test", nil},
		{"Verification code:", "bob@box.test", nil},
	} {
		if got := askpassIDs(c.prompt, c.destination, key, "host", "identity", "key"); !slices.Equal(got, c.want) {
			t.Errorf("%q for %q: got %v, want %v", c.prompt, c.destination, got, c.want)
		}
	}
}

func TestRemoveStaleKnownHostsFiles(t *testing.T) {
	dir := t.TempDir()
	for _, name := range []string{"TMP", "TEMP", "TMPDIR"} {
		t.Setenv(name, dir)
	}
	old, fresh, other := filepath.Join(dir, "kaliumterm-known-hosts-1"), filepath.Join(dir, "kaliumterm-known-hosts-2"), filepath.Join(dir, "other")
	for _, path := range []string{old, fresh, other} {
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	past := time.Now().Add(-48 * time.Hour)
	for _, path := range []string{old, other} {
		if err := os.Chtimes(path, past, past); err != nil {
			t.Fatal(err)
		}
	}
	removeStaleKnownHostsFiles()
	for path, want := range map[string]bool{old: false, fresh: true, other: true} {
		if _, err := os.Stat(path); (err == nil) != want {
			t.Errorf("%s exists %v, want %v", filepath.Base(path), err == nil, want)
		}
	}
}

func TestDirectoryUserNames(t *testing.T) {
	for _, user := range []string{`CORP\jane`, "jane@corp.test", "jane+x"} {
		destination := user + "@srv"
		if _, args, err := (sessionOptions{Destination: destination}).command(); err != nil || args[len(args)-1] != destination {
			t.Errorf("%s: %v, %v", destination, args, err)
		}
		for _, prompt := range []string{destination + "'s password:", "(" + destination + ") Password:"} {
			if ids := askpassIDs(prompt, destination, "", "host", "identity", "key"); !slices.Equal(ids, []string{"host", "identity"}) {
				t.Errorf("%q: %v", prompt, ids)
			}
		}
		if ids := askpassIDs(user+"@other's password:", destination, "", "host", "identity", "key"); ids != nil {
			t.Errorf("%s: answered another host's prompt", user)
		}
		pinned := sessionOptions{Destination: destination, workspaceKeys: []storage.KnownHost{{Host: "srv"}}}
		if !pinned.hasPinnedHost() {
			t.Errorf("%s: known host not found", destination)
		}
	}
	for _, bad := range []string{"-oX@srv", "a b@srv", "a;b@srv", "@srv", "jane@"} {
		if _, _, err := (sessionOptions{Destination: bad}).command(); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

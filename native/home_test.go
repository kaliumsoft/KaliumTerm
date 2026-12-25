package native

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func hostIDs(hosts []storage.Host) []string {
	ids := make([]string, len(hosts))
	for i, h := range hosts {
		ids[i] = h.ID
	}
	return ids
}

func TestSortHosts(t *testing.T) {
	hosts := []storage.Host{
		{ID: "a", Label: "beta", Address: "10.0.0.2", Group: "Work"},
		{ID: "b", Label: "Alpha", Address: "10.0.0.9", Group: ""},
		{ID: "c", Label: "gamma", Address: "10.0.0.1", Group: "Home"},
		{ID: "d", Label: "", Address: "10.0.0.1", Port: 2222, Group: "Work"},
	}
	now := time.Now()
	last := map[string]time.Time{"c": now.Add(-time.Hour), "a": now}
	for _, test := range []struct {
		by   string
		want []string
	}{
		{sortLastUsed, []string{"a", "c", "d", "b"}},
		{sortName, []string{"d", "b", "a", "c"}},
		{sortAddress, []string{"c", "d", "a", "b"}},
		{sortGroup, []string{"c", "d", "a", "b"}},
	} {
		if got := hostIDs(sortHosts(hosts, test.by, last)); !slices.Equal(got, test.want) {
			t.Errorf("sorted by %s: %v, want %v", test.by, got, test.want)
		}
	}
	names, members := hostGroups(sortHosts(hosts, sortName, nil))
	if !slices.Equal(names, []string{"Home", "Work", ""}) || !slices.Equal(hostIDs(members["Work"]), []string{"d", "a"}) {
		t.Fatalf("groups %v %v", names, members)
	}
}

func TestLastUsed(t *testing.T) {
	data := storage.Data{
		Hosts: []storage.Host{{ID: "box", Label: "Box", Address: "box.test"}, {ID: "bare", Username: "me", Address: "bare.test"}},
		Logs: []storage.LogEntry{
			{Title: "Box", Target: "root@box.test", Started: "2026-01-02T10:00:00Z"},
			{Title: "Box", Target: "root@box.test", Started: "2026-03-04T10:00:00Z"},
			{Title: "Box", Target: "root@elsewhere.test", Started: "2026-06-01T10:00:00Z"},
			{Title: "me@bare.test", Target: "me@bare.test", Started: "2026-02-01T10:00:00Z"},
		},
	}
	last := lastUsed(data, nil)
	if want, _ := time.Parse(time.RFC3339, "2026-03-04T10:00:00Z"); !last["box"].Equal(want) {
		t.Fatalf("box last used %v", last["box"])
	}
	if want, _ := time.Parse(time.RFC3339, "2026-02-01T10:00:00Z"); !last["bare"].Equal(want) {
		t.Fatalf("bare last used %v", last["bare"])
	}
	now := time.Now()
	if last = lastUsed(data, map[string]time.Time{"bare": now}); !last["bare"].Equal(now) {
		t.Fatal("this run's connection not counted")
	}
	if got := usedText(time.Time{}, now); got != "Never used" {
		t.Fatal(got)
	}
	if got := usedText(now.Add(-3*time.Hour), now); got != "Used 3 h ago" {
		t.Fatal(got)
	}
}

func TestHomeScreen(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// The workspace's context is over, so that a card clicked by mistake
	// starts no ssh.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	for _, host := range []string{
		`{"label":"Zeta","address":"zeta.test"}`,
		`{"label":"Alpha","address":"alpha.test","group":"Lab"}`,
		`{"label":"Mid","address":"mid.test"}`,
	} {
		if _, err := w.saveCollection("hosts", []byte(host)); err != nil {
			t.Fatal(err)
		}
	}
	a := newNativeApp(w, errNoTerminal)
	var mid string
	for _, h := range store.Snapshot().Hosts {
		if h.Label == "Mid" {
			mid = h.ID
		}
	}
	a.home.used.Set(map[string]time.Time{mid: time.Now()})
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatalf("click %q: %v (texts %q)", label, err, tt.Texts())
		}
	}
	order := func() []string {
		var names []string
		for _, info := range tt.AccessAll() {
			if info.Role == ui.RoleButton && len(info.Name) > len("Connect to ") && info.Name[:len("Connect to ")] == "Connect to " {
				names = append(names, info.Name[len("Connect to "):])
			}
		}
		return names
	}
	if got := order(); !slices.Equal(got, []string{"Mid", "Alpha", "Zeta"}) {
		t.Fatalf("cards by last use: %v (texts %q)", got, tt.Texts())
	}
	if !tt.HasText("Used just now") || !tt.HasText("Never used") || !tt.HasText("Lab") {
		t.Fatalf("card details: %q", tt.Texts())
	}
	a.update(func() { a.home.sort.Set(sortName) })
	tt.Frame()
	if got := order(); !slices.Equal(got, []string{"Alpha", "Mid", "Zeta"}) {
		t.Fatalf("cards by name: %v", got)
	}

	// A new group takes the hosts chosen for it and shows the groups.
	click("New group")
	click("Group name")
	tt.Type("Prod")
	click("Zeta")
	click("Save")
	waitFor(t, tt, "the group saved", func() bool { return a.editing.Peek() == nil })
	for _, h := range store.Snapshot().Hosts {
		if want := map[string]string{"Zeta": "Prod", "Alpha": "Lab", "Mid": ""}[h.Label]; h.Group != want {
			t.Fatalf("%s in group %q", h.Label, h.Group)
		}
	}
	waitFor(t, tt, "the groups shown", func() bool { return a.data.Peek().Settings.ShowGroups })
	if !a.data.Peek().Settings.ShowGroups || !tt.HasText("Prod · 1") || !tt.HasText("No group · 1") {
		t.Fatalf("grouped view: %q", tt.Texts())
	}
	if got := order(); !slices.Equal(got, []string{"Alpha", "Zeta", "Mid"}) {
		t.Fatalf("cards in groups: %v", got)
	}
	// Show groups is saved, so a restart keeps it.
	if !store.Snapshot().Settings.ShowGroups {
		t.Fatal("Show groups not saved")
	}
	// The Library shows the groups too, and turns them off for both.
	a.update(a.openLibrary)
	tt.Frame()
	if n := strings.Count(strings.Join(tt.Texts(), "\n"), "Prod · 1"); n != 2 {
		t.Fatalf("Library groups: %d headings (texts %q)", n, tt.Texts())
	}
	if err := tt.Click("Show groups"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "groups off", func() bool { return !a.data.Peek().Settings.ShowGroups })
	tt.Frame()
	if tt.HasText("Prod · 1") {
		t.Fatalf("groups still shown: %q", tt.Texts())
	}
	a.update(func() { a.library.open.Set(false) })
	tt.Frame()
	// A group needs a name and a host.
	click("New group")
	click("Save")
	waitFor(t, tt, "the editor's error", func() bool { return tt.HasText("Enter a group name of up to 120 characters") })
	click("Cancel")

	// A card's menu chooses its icon, without connecting.
	zeta := ""
	for _, h := range store.Snapshot().Hosts {
		if h.Label == "Zeta" {
			zeta = h.ID
		}
	}
	usedBefore := len(a.home.used.Peek())
	if tt.HasExactText("Ub") {
		t.Fatal("an Ubuntu tile before any system is known")
	}
	click("Options for Zeta")
	if err := tt.ChooseMenuItem("Icon", "Ubuntu"); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "the chosen icon", func() bool { return a.home.systems.Peek()[zeta].OS == "ubuntu" })
	tt.Frame()
	if !tt.HasExactText("Ub") {
		t.Fatalf("Ubuntu tile not shown: %q", tt.Texts())
	}
	if len(a.home.used.Peek()) != usedBefore || len(w.sessions) != 0 {
		t.Fatal("the card's menu connected")
	}
	if saved := w.hostSystemsSaved()[zeta]; saved != (hostOSRecord{OS: "ubuntu", Chosen: true}) {
		t.Fatalf("saved %+v", saved)
	}
}

// errNoTerminal stands for a terminal library that did not load, so that
// the test makes no terminals.
var errNoTerminal = errors.New("no terminal in this test")

func TestUnnamedLocalHostIsShownAndUsed(t *testing.T) {
	h := storage.Host{ID: "x", Protocol: storage.ProtocolLocal, Shell: "zsh"}
	v6 := storage.Host{ID: "y", Protocol: storage.ProtocolSSH, Address: "::1", Username: "al", Port: 2222}
	at := time.Now().Format(time.RFC3339)
	last := lastUsed(storage.Data{Hosts: []storage.Host{h, v6}, Logs: []storage.LogEntry{{Title: "zsh", Started: at}, {Title: "al@::1", Target: "al@::1", Started: at}}}, nil)
	if last["x"].IsZero() || last["y"].IsZero() {
		t.Fatalf("last used %v", last)
	}
	if got := hostTarget(v6); got != "al@[::1]:2222" {
		t.Fatalf("target %q", got)
	}
}

package native

import (
	"strings"
	"testing"
	"time"

	"kaliumterm/storage"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
)

func TestFilterLogs(t *testing.T) {
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.UTC)
	logs := []storage.LogEntry{
		{ID: "a", Title: "web", Target: "root@web.test", Started: "2026-03-30T10:00:00Z"},
		{ID: "b", Title: "db", Target: "admin@db.test", Started: "2026-01-02T10:00:00Z"},
		{ID: "c", Title: "zsh", Started: "2026-03-01T10:00:00Z"},
	}
	for name, tc := range map[string]struct {
		f    logFilter
		want string
	}{
		"all":   {logFilter{}, "abc"},
		"host":  {logFilter{host: "DB"}, "b"},
		"user":  {logFilter{user: "root"}, "a"},
		"newer": {logFilter{newer: "7d"}, "a"},
		"older": {logFilter{older: "2026-02-01"}, "b"},
		"mix":   {logFilter{host: "test", newer: "2026-01-01", older: "7d"}, "b"},
	} {
		got, err := filterLogs(logs, tc.f, now)
		ids := ""
		for _, l := range got {
			ids += l.ID
		}
		if err != nil || ids != tc.want {
			t.Errorf("%s: got %q (%v), want %q", name, ids, err, tc.want)
		}
	}
	if got, err := filterLogs(logs, logFilter{older: "yesterday"}, now); err == nil || len(got) != 0 {
		t.Errorf("bad date: %v, %v", got, err)
	}
	var out strings.Builder
	if err := writeLogsCSV(&out, []storage.LogEntry{{Title: "=1+1", Target: "u@h"}}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), ",,'=1+1,u,h,") {
		t.Errorf("csv: %q", out.String())
	}
}

func TestDeleteSelectedLogsSparesHidden(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, title := range []string{"keep", "drop"} {
		if err := store.AddLog(storage.LogEntry{Title: title, Started: "2026-01-02T10:00:00Z"}, false); err != nil {
			t.Fatal(err)
		}
	}
	a := newNativeApp(&workspace{ctx: t.Context(), store: store}, nil)
	a.pickExport = func(*mygo.Window) (string, error) { return "", nil }
	a.openLibrary()
	a.library.collection.Set(collectionByKey("logs").title)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	click := func(label string) {
		t.Helper()
		tt.Frame()
		if err := tt.Click(label); err != nil {
			t.Fatal(err)
		}
		tt.Frame()
	}
	click("Select all")
	a.library.logHost.Set("drop") // "keep" stays selected, but hidden
	click("Delete selected")
	click("Delete")
	if logs := store.Snapshot().Logs; len(logs) != 1 || logs[0].Title != "keep" {
		t.Fatalf("logs %+v", logs)
	}
}

package native

import (
	"encoding/csv"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"

	"kaliumterm/i18n"
	"kaliumterm/storage"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// logFilter is what the Session logs view narrows its list by. An empty
// field matches everything.
type logFilter struct {
	search, host, user, newer, older string
}

// parseLogTime reads a date (2026-01-31) or an age in days (7d).
func parseLogTime(value string, now time.Time) (time.Time, bool) {
	if days, ok := strings.CutSuffix(value, "d"); ok {
		n, err := strconv.Atoi(days)
		return now.AddDate(0, 0, -n), err == nil && n >= 0
	}
	at, err := time.ParseInLocation(time.DateOnly, value, time.Local)
	return at, err == nil
}

// logUserHost splits a log's target; the user is empty if it names none.
func logUserHost(target string) (user, host string) {
	if at := strings.LastIndex(target, "@"); at >= 0 {
		return target[:at], target[at+1:]
	}
	return "", target
}

// filterLogs returns the logs that match every set field of f. A date it
// cannot read is an error and matches nothing, so that a typo never widens
// what "Delete selected" reaches.
func filterLogs(logs []storage.LogEntry, f logFilter, now time.Time) ([]storage.LogEntry, error) {
	var newer, older time.Time
	for _, bound := range []struct {
		text string
		to   *time.Time
	}{{f.newer, &newer}, {f.older, &older}} {
		if text := strings.TrimSpace(bound.text); text != "" {
			at, ok := parseLogTime(text, now)
			if !ok {
				return nil, fmt.Errorf(i18n.T("%q is not a date (2026-01-31) or a number of days (7d)"), text)
			}
			*bound.to = at
		}
	}
	has := func(value, part string) bool {
		return strings.Contains(strings.ToLower(value), strings.ToLower(strings.TrimSpace(part)))
	}
	var matched []storage.LogEntry
	for _, l := range logs {
		user, host := logUserHost(l.Target)
		if !has(l.Title+" "+l.Target+" "+l.Started+" "+l.Result, f.search) ||
			!has(l.Title+"\n"+host, f.host) || !has(user, f.user) {
			continue
		}
		if !newer.IsZero() || !older.IsZero() {
			started, err := time.Parse(time.RFC3339, l.Started)
			if err != nil || !newer.IsZero() && started.Before(newer) || !older.IsZero() && !started.Before(older) {
				continue
			}
		}
		matched = append(matched, l)
	}
	return matched, nil
}

// writeLogsCSV writes logs as CSV. A cell that a spreadsheet would run as a
// formula is quoted with an apostrophe.
func writeLogsCSV(w io.Writer, logs []storage.LogEntry) error {
	out := csv.NewWriter(w)
	_ = out.Write([]string{"started", "ended", "title", "user", "host", "result"})
	for _, l := range logs {
		user, host := logUserHost(l.Target)
		row := []string{l.Started, l.Ended, l.Title, user, host, l.Result}
		for i, cell := range row {
			if cell != "" && strings.ContainsRune("=+-@\t\r", rune(cell[0])) {
				row[i] = "'" + cell
			}
		}
		_ = out.Write(row)
	}
	out.Flush()
	return out.Error()
}

func (w *workspace) deleteLogs(ids map[string]bool) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	if err := w.store.Update(func(data *storage.Data) error {
		data.Logs = slices.DeleteFunc(data.Logs, func(l storage.LogEntry) bool { return ids[l.ID] })
		return nil
	}); err != nil {
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

// pickExport shows the system's save dialog, and blocks.
func pickExport(parent *mygo.Window) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: i18n.T("Export session logs")})
}

func (l *libraryState) pickedLog(id string) *ui.Signal[bool] {
	if l.picked[id] == nil {
		l.picked[id] = ui.NewSignal(false)
	}
	return l.picked[id]
}

func (a *nativeApp) logFilterRow() {
	l := a.library
	ui.Row().Style(toolbarStyle).Children(func() {
		input := func(value *ui.Signal[string], label, hint string) {
			ui.TextInput(value).Placeholder(hint).Label(label).Style(s.Grow(1), s.MinWidth(100))
		}
		input(l.logHost, i18n.T("Filter by host"), i18n.T("Host"))
		input(l.logUser, i18n.T("Filter by user"), i18n.T("User"))
		input(l.logNewer, i18n.T("Newer than"), i18n.T("Newer than: date or 7d"))
		input(l.logOlder, i18n.T("Older than"), i18n.T("Older than: date or 30d"))
	})
}

// libraryLogs lists the session logs that match the filters. Export and
// Delete act on the selected ones among those shown, never on hidden ones.
func (a *nativeApp) libraryLogs(f logFilter, data storage.Data) {
	l := a.library
	shown, err := filterLogs(data.Logs, f, time.Now())
	if err != nil {
		ui.Text(err.Error()).Role(ui.RoleAlert).Style(s.TextColor(s.Palette.Accent))
		return
	}
	if len(shown) == 0 {
		if f == (logFilter{}) {
			ui.Text(i18n.T("No session logs yet")).Style(mutedText)
		} else {
			ui.Text(i18n.T("No matches in session logs")).Style(mutedText)
		}
		return
	}
	selected := func() []storage.LogEntry {
		var picked []storage.LogEntry
		for _, entry := range shown {
			if l.pickedLog(entry.ID).Get() {
				picked = append(picked, entry)
			}
		}
		return picked
	}
	selectAll := func(on bool) {
		for _, entry := range shown {
			l.pickedLog(entry.ID).Set(on)
		}
	}
	ui.Row().Style(toolbarStyle).Children(func() {
		ui.Dynamic(func() {
			count := len(selected())
			ui.Row().Style(toolbarStyle).Children(func() {
				ui.Text(i18n.T("%d of %d selected", count, len(shown))).Style(smallMuted)
				ui.Button(i18n.T("Select all")).OnClick(func() { selectAll(true) })
				ui.Button(i18n.T("Clear selection")).OnClick(func() { selectAll(false) })
				export := ui.Button(i18n.T("Export…")).OnClick(func() { a.exportLogs(selected()) })
				remove := ui.Button(i18n.T("Delete selected")).OnClick(func() { a.deleteSelectedLogs(selected()) })
				if count == 0 {
					export.Disabled(true).Tooltip(i18n.T("Select one or more sessions first"))
					remove.Disabled(true).Tooltip(i18n.T("Select one or more sessions first"))
				}
			})
		})
	})
	for _, entry := range shown {
		ui.Row().Style(recordStyle).Children(func() {
			ui.Checkbox(l.pickedLog(entry.ID), "").Label(i18n.T("Select %s %s", entry.Title, entry.Started))
			ui.Column().Style(recordText).Children(func() {
				ui.Text(entry.Title).Style(s.FontWeight(s.Semibold))
				details := entry.Started + " · " + i18n.T(entry.Result)
				if entry.Target != "" && entry.Target != entry.Title {
					details = entry.Target + " · " + details
				}
				ui.Text(details).Style(smallMuted)
			})
			ui.Button(i18n.T("Delete")).Label(i18n.T("Delete %s", entry.Title)).OnClick(func() { a.deleteSelectedLogs([]storage.LogEntry{entry}) })
		})
	}
}

func (a *nativeApp) exportLogs(logs []storage.LogEntry) {
	pick, window := a.pickExport, a.win
	go func() {
		path, err := pick(window)
		if err == nil && path == "" {
			return // cancelled
		}
		if err == nil {
			var out strings.Builder
			if err = writeLogsCSV(&out, logs); err == nil {
				err = os.WriteFile(path, []byte(out.String()), 0o600)
			}
		}
		a.update(func() {
			if err != nil {
				a.library.message.Set(i18n.T("Export failed: %s", err.Error()))
				return
			}
			a.library.message.Set(i18n.T("Exported %d sessions to %s", len(logs), path))
		})
	}()
}

func (a *nativeApp) deleteSelectedLogs(logs []storage.LogEntry) {
	ids := make(map[string]bool, len(logs))
	for _, entry := range logs {
		ids[entry.ID] = true
	}
	title := i18n.T("Delete %d session logs?", len(logs))
	if len(logs) == 1 {
		title = i18n.T("Delete %s?", logs[0].Title)
	}
	a.ask(&confirmRequest{title: title, ok: i18n.T("Delete"), destructive: true, onOK: a.libraryAction(func() error {
		data, err := a.w.deleteLogs(ids)
		if err != nil {
			return err
		}
		a.data.Set(data)
		return nil
	})})
}

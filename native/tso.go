package native

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"time"

	kalium3270 "github.com/kaliumsoft/Kalium3270"

	"kaliumterm/i18n"
)

// Drives a TSO session at its READY prompt. Nothing is sent to a screen that is
// not recognized: it could be an editor or another program.

// mainframeScreen is the part of a *kalium3270.Session that types commands.
type mainframeScreen interface {
	Snapshot() kalium3270.Screen
	Type(text string) error
	Enter() error
	Clear() error
}

// Variables, so that tests do not wait.
var (
	tsoQuiet = 400 * time.Millisecond
	tsoLimit = 20 * time.Second
)

var errUnrecognized = i18n.Error("Unrecognized screen, see the terminal")

// screenRows are the screen's lines, without trailing blanks.
func screenRows(sc kalium3270.Screen) []string {
	rows := make([]string, sc.Rows)
	for i := range rows {
		var b strings.Builder
		for _, c := range sc.Cells[i*sc.Cols : (i+1)*sc.Cols] {
			b.WriteRune(max(c.Rune, ' '))
		}
		rows[i] = strings.TrimRight(b.String(), " ")
	}
	return rows
}

// screenTail is the last non-blank line.
func screenTail(sc kalium3270.Screen) string {
	rows := screenRows(sc)
	for i := len(rows) - 1; i >= 0; i-- {
		if rows[i] != "" {
			return strings.TrimSpace(rows[i])
		}
	}
	return ""
}

func tsoRecognized(sc kalium3270.Screen) bool {
	tail := screenTail(sc)
	return tail == "READY" || strings.HasSuffix(tail, "***")
}

// tsoSettle waits for an unlocked screen that stopped changing and, with done,
// that done accepts.
func tsoSettle(ctx context.Context, h mainframeScreen, done func(kalium3270.Screen) bool) (kalium3270.Screen, error) {
	deadline, since, last := time.Now().Add(tsoLimit), time.Now(), ""
	for {
		if err := ctx.Err(); err != nil {
			return kalium3270.Screen{}, err
		}
		sc := h.Snapshot()
		unlocked := sc.Lock == kalium3270.Unlocked && sc.PendingKeys == 0 && !sc.Transfer
		if text := sc.Text(); text != last || !unlocked {
			last, since = text, time.Now()
		}
		if unlocked && time.Since(since) >= tsoQuiet && (done == nil || done(sc)) {
			return sc, nil
		}
		if time.Now().After(deadline) {
			return sc, errUnrecognized
		}
		select {
		case <-ctx.Done():
		case <-time.After(tsoQuiet / 8):
		}
	}
}

// tsoBlank waits for the READY prompt and clears the screen for a command.
func tsoBlank(ctx context.Context, h mainframeScreen) error {
	sc, err := tsoSettle(ctx, h, nil)
	if err != nil {
		return err
	}
	if screenTail(sc) != "READY" {
		return errUnrecognized
	}
	if err := h.Clear(); err != nil {
		return err
	}
	if sc, err = tsoSettle(ctx, h, nil); err != nil {
		return err
	}
	if tail := screenTail(sc); tail != "" && tail != "READY" {
		return errUnrecognized
	}
	return nil
}

// tsoPages collects the output on the screens after sent, pressing Enter after
// each "***" until READY.
func tsoPages(ctx context.Context, h mainframeScreen, sent string) ([]string, error) {
	var lines []string
	for {
		sc, err := tsoSettle(ctx, h, func(sc kalium3270.Screen) bool { return sc.Text() != sent && tsoRecognized(sc) })
		if err != nil {
			return lines, err
		}
		tail, rows := screenTail(sc), screenRows(sc)
		last := len(rows) - 1
		for rows[last] == "" {
			last--
		}
		if tail == "READY" {
			rows = rows[:last]
		} else {
			rows = rows[:last+1]
			rows[last] = strings.TrimRight(strings.TrimSuffix(rows[last], "***"), " ")
		}
		for _, row := range rows {
			if row != "" {
				lines = append(lines, row)
			}
		}
		if tail == "READY" {
			return lines, nil
		}
		sent = sc.Text()
		if err := ctx.Err(); err != nil {
			return lines, err
		}
		if err := h.Enter(); err != nil {
			return lines, err
		}
	}
}

// tsoCommand runs one command and returns its output lines.
func tsoCommand(ctx context.Context, h mainframeScreen, command string) ([]string, error) {
	if err := tsoBlank(ctx, h); err != nil {
		return nil, err
	}
	if err := h.Type(command); err != nil {
		return nil, err
	}
	sent := h.Snapshot().Text()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := h.Enter(); err != nil {
		return nil, err
	}
	lines, err := tsoPages(ctx, h, sent)
	if len(lines) > 0 && strings.TrimSpace(lines[0]) == command {
		lines = lines[1:]
	}
	return lines, err
}

var (
	tsoQualifier = regexp.MustCompile(`^[A-Z@#$][A-Z0-9@#$-]{0,7}$`)
	tsoMember    = regexp.MustCompile(`^[A-Z@#$][A-Z0-9@#$]{0,7}$`)
)

func validDataset(name string) bool {
	return len(name) <= 44 && !slices.ContainsFunc(strings.Split(name, "."), func(q string) bool { return !tsoQualifier.MatchString(q) })
}

// parseHostName splits "DATA.SET" or "DATA.SET(MEMBER)", without quotes.
func parseHostName(name string) (dataset, member string, err error) {
	dataset, member, found := strings.Cut(strings.ToUpper(strings.TrimSpace(name)), "(")
	if found {
		var closed bool
		if member, closed = strings.CutSuffix(member, ")"); !closed || !tsoMember.MatchString(member) {
			return "", "", errors.New(i18n.T("A member name is 1 to 8 of A-Z, 0-9, @, # and $, not starting with a digit"))
		}
	}
	if !validDataset(dataset) {
		return "", "", errors.New(i18n.T("A dataset name is up to 44 characters, in parts of 1 to 8 of A-Z, 0-9, @, #, $ and - split by dots, none starting with a digit"))
	}
	return dataset, member, nil
}

// suggestName is a member name, or a qualifier, made from a local file's name.
func suggestName(file string) string {
	if i := strings.LastIndexByte(file, '.'); i > 0 {
		file = file[:i]
	}
	var out []rune
	for _, r := range strings.ToUpper(file) {
		if r >= 'A' && r <= 'Z' || strings.ContainsRune("@#$", r) || r >= '0' && r <= '9' && len(out) > 0 {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return "FILE"
	}
	return string(out[:min(len(out), 8)])
}

// hostError is what the host said instead of what was asked for.
func hostError(lines []string) error {
	words := strings.Fields(strings.Join(lines, " "))
	if len(words) == 0 {
		return errUnrecognized
	}
	return errors.New(strings.Join(words, " "))
}

// tsoDatasets lists the non-VSAM datasets under prefix.
func tsoDatasets(ctx context.Context, h mainframeScreen, prefix string) ([]string, error) {
	if !validDataset(prefix) {
		return nil, fmt.Errorf(i18n.T("%q is not a dataset name prefix"), prefix)
	}
	lines, err := tsoCommand(ctx, h, "LISTCAT LEVEL("+prefix+")")
	if err != nil {
		return nil, err
	}
	var names []string
	for _, line := range lines {
		if f := strings.Fields(line); len(f) >= 3 && f[0] == "NONVSAM" && validDataset(f[len(f)-1]) {
			names = append(names, f[len(f)-1])
		}
	}
	if len(names) == 0 {
		return nil, hostError(lines)
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// tsoDataset is what LISTDS says of a dataset.
type tsoDataset struct {
	Sequential bool // it has no members
	Members    []string
}

// tsoMembers lists the members of a dataset.
func tsoMembers(ctx context.Context, h mainframeScreen, dataset string) (tsoDataset, error) {
	var d tsoDataset
	if !validDataset(dataset) {
		return d, fmt.Errorf(i18n.T("%q is not a dataset name"), dataset)
	}
	lines, err := tsoCommand(ctx, h, "LISTDS '"+dataset+"' MEMBERS")
	if err != nil {
		return d, err
	}
	i := slices.IndexFunc(lines, func(l string) bool { return strings.HasPrefix(strings.TrimSpace(l), "--RECFM") })
	if i < 0 || i+1 >= len(lines) {
		return d, hostError(lines)
	}
	if f := strings.Fields(lines[i+1]); len(f) > 0 && f[len(f)-1] == "PS" {
		d.Sequential = true
		return d, nil
	}
	members := false
	for _, line := range lines[i+2:] {
		switch f := strings.Fields(line); {
		case len(f) == 0:
		case f[0] == "--MEMBERS--":
			members = true
		case members && tsoMember.MatchString(f[0]):
			d.Members = append(d.Members, f[0])
		}
	}
	slices.Sort(d.Members)
	d.Members = slices.Compact(d.Members)
	return d, nil
}

// tsoDelete deletes "DATA.SET" or "DATA.SET(MEMBER)" and returns what the host
// said about it.
func tsoDelete(ctx context.Context, h mainframeScreen, name string) ([]string, error) {
	if _, _, err := parseHostName(name); err != nil || name != strings.ToUpper(strings.TrimSpace(name)) {
		return nil, fmt.Errorf(i18n.T("%q is not a dataset or member name"), name)
	}
	return tsoCommand(ctx, h, "DELETE '"+name+"'")
}

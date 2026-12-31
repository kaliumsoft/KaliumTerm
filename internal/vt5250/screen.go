package vt5250

import (
	"fmt"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/i18n"
)

// View is the user's choices about the screen, the mouse and the keypad. The
// zero value is the default.
type View struct {
	NoHotspots    bool `json:"no_hotspots,omitempty"`
	Ruler         bool `json:"ruler,omitempty"`
	Crosshair     bool `json:"crosshair,omitempty"`
	Separators    bool `json:"column_separators,omitempty"`
	NoDoubleClick bool `json:"no_double_click,omitempty"`
	NoWheel       bool `json:"no_wheel,omitempty"`
	// Decimal and Group separate the digits of the numbers of a sum: "" is
	// "." and no grouping.
	Decimal string `json:"decimal,omitempty"`
	Group   string `json:"group,omitempty"`
	// HiddenKeys are the actions whose keypad buttons do not show.
	HiddenKeys []string `json:"hidden_keys,omitempty"`
}

// Valid reports whether the separators can be told apart.
func (v View) Valid() bool {
	decimal := v.Decimal == "" || v.Decimal == "." || v.Decimal == ","
	group := v.Group == "" || v.Group == "." || v.Group == "," || v.Group == " " || v.Group == "'"
	point := v.Decimal
	if point == "" {
		point = "."
	}
	return decimal && group && v.Group != point && len(v.HiddenKeys) <= len(actions)
}

func (t *Terminal) view() View {
	if t.Library != nil {
		return t.Library.View()
	}
	return View{}
}

// Event asks the app for what the terminal cannot do itself: the action
// named, or with URL to open the address a click was on.
type Event struct{ Action, URL string }

// OnEvent has notify called for events, on any goroutine and with the input
// locked: it must not block or call back into the terminal.
func (t *Terminal) OnEvent(notify func(Event)) {
	t.mu.Lock()
	t.events = notify
	t.mu.Unlock()
}

func (t *Terminal) emit(e Event) {
	t.mu.Lock()
	notify := t.events
	t.mu.Unlock()
	if notify != nil {
		notify(e)
	}
}

// Redraw draws the screen again, after the View changed.
func (t *Terminal) Redraw() { t.invalidate() }

// Snapshot is the screen as the session has it.
func (t *Terminal) Snapshot() kalium5250.Screen { return t.s.Snapshot() }

// TypeChar types r at the cursor, as a key does.
func (t *Terminal) TypeChar(r rune) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.copied = false
	t.act(Step{Action: stepType, Text: string(r)})
}

// Area is a rectangle of screen positions, both corners included.
type Area struct{ Top, Left, Bottom, Right int }

func (a Area) has(row, col int) bool {
	return row >= a.Top && row <= a.Bottom && col >= a.Left && col <= a.Right
}

// WholeScreen is the area of all of sc.
func WholeScreen(sc kalium5250.Screen) Area { return Area{0, 0, sc.Rows - 1, sc.Cols - 1} }

// AreaText is the text of the area as lines. Hidden positions are blank.
func AreaText(sc kalium5250.Screen, a Area) string {
	var lines []string
	for row := max(a.Top, 0); row <= min(a.Bottom, sc.Rows-1); row++ {
		var b strings.Builder
		for col := max(a.Left, 0); col <= min(a.Right, sc.Cols-1); col++ {
			c := sc.At(row, col)
			switch {
			case c.DBCS == kalium5250.DBCSTrail:
			case c.Hidden || c.Attribute || !unicode.IsPrint(c.Rune) && c.Rune != ideographicSpace:
				b.WriteByte(' ')
			default:
				b.WriteRune(c.Rune)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

// Selected is the rectangle the user dragged over, if any.
func (t *Terminal) Selected() (Area, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	m := t.mouse
	if !m.selected {
		return Area{}, false
	}
	return Area{min(m.row, m.endRow), min(m.col, m.endCol), max(m.row, m.endRow), max(m.col, m.endCol)}, true
}

func (t *Terminal) clearSelection() {
	t.mu.Lock()
	was := t.mouse.selected
	t.mouse.selected, t.mouse.dragging = false, false
	t.mu.Unlock()
	if was {
		t.invalidate()
	}
}

// mouseState is guarded by Terminal.mu.
type mouseState struct {
	row, col, endRow, endCol int // of the drag
	dragging, selected       bool
	lastRow, lastCol         int // of the last click
	lastClick, lastWheel     time.Time
}

const (
	doubleClick = 500 * time.Millisecond
	wheelPause  = 200 * time.Millisecond // one notch may report several times
)

// pointer handles an SGR mouse report; final is 'M' for a press or a move.
func (t *Terminal) pointer(button, row, col int, final byte) {
	sc := t.s.Snapshot()
	inside := row >= 0 && row < sc.Rows && col >= 0 && col < sc.Cols
	switch {
	case button == 0 && final == 'M':
		t.clearSelection()
		if !inside {
			return
		}
		if t.CancelPlay() { // the press only stops the macro: no click, drag or double click
			t.forgetClick()
			return
		}
		t.mu.Lock()
		t.mouse.row, t.mouse.col, t.mouse.endRow, t.mouse.endCol, t.mouse.dragging = row, col, row, col, true
		t.mu.Unlock()
		t.click(row, col)
	case button == 32 && final == 'M': // a move with the button held
		t.mu.Lock()
		m := &t.mouse
		changed := false
		if m.dragging {
			row, col = min(max(row, 0), sc.Rows-1), min(max(col, 0), sc.Cols-1)
			changed = row != m.endRow || col != m.endCol
			m.endRow, m.endCol = row, col
			m.selected = m.selected || changed
		}
		t.mu.Unlock()
		if changed {
			t.invalidate()
		}
	case button == 0 && final == 'm':
		t.release()
	case (button == 64 || button == 65) && final == 'M' && inside && !t.view().NoWheel:
		t.mu.Lock()
		now := time.Now()
		quick := now.Sub(t.mouse.lastWheel) < wheelPause
		if !quick {
			t.mouse.lastWheel = now
		}
		t.mu.Unlock()
		if !quick {
			name := "roll-up" // the wheel towards the user pages down
			if button == 64 {
				name = "roll-down"
			}
			t.clearSelection()
			t.act(Step{Action: name})
		}
	}
}

// release ends a click that was not a drag: a hotspot acts, and the second
// click on a position sends Enter.
func (t *Terminal) release() {
	t.mu.Lock()
	m := &t.mouse
	clicked := m.dragging && !m.selected
	m.dragging = false
	row, col := m.row, m.col
	now := time.Now()
	double := clicked && row == m.lastRow && col == m.lastCol && now.Sub(m.lastClick) < doubleClick
	if clicked {
		m.lastRow, m.lastCol, m.lastClick = row, col, now
	}
	t.mu.Unlock()
	if !clicked {
		return
	}
	view, sc := t.view(), t.s.Snapshot()
	if !view.NoHotspots {
		for _, h := range Hotspots(sc) {
			if h.Row == row && col >= h.Col && col < h.End {
				t.forgetClick()
				if h.URL != "" {
					if !t.copied {
						t.emit(Event{URL: h.URL})
					}
				} else {
					t.act(Step{Action: fmt.Sprintf("f%d", h.PF)})
				}
				return
			}
		}
	}
	if !double || view.NoDoubleClick {
		return
	}
	for _, f := range sc.Selections { // two clicks toggled it twice
		for _, c := range f.Choices {
			if f.Kind.Multiple() && c.Row == row && col >= c.Col && col < c.Col+c.Width {
				return
			}
		}
	}
	t.forgetClick()
	t.act(Step{Action: "enter"})
}

func (t *Terminal) forgetClick() {
	t.mu.Lock()
	t.mouse.lastClick = time.Time{}
	t.mu.Unlock()
}

// Hotspot is a part of a row, from Col to before End, that a click acts on:
// it opens URL, or sends function key PF.
type Hotspot struct {
	Row, Col, End int
	URL           string
	PF            int
}

var (
	urlPattern    = regexp.MustCompile(`(?i)\bhttps?://[^\s<>"'|]+`)
	emailPattern  = regexp.MustCompile(`[A-Za-z0-9._%+-]+@[A-Za-z0-9-]+(\.[A-Za-z0-9-]+)*\.[A-Za-z]{2,}`)
	legendPattern = regexp.MustCompile(`(?:^| )F(2[0-4]|1[0-9]|[1-9])=`)
)

// Hotspots finds web and e-mail addresses and function key legends, as
// "F3=Exit", in what the host shows outside input and hidden fields.
// shortcut: an address that wraps to the next row is cut at the row's end.
func Hotspots(sc kalium5250.Screen) []Hotspot {
	var out []Hotspot
	runes := make([]rune, sc.Cols)
	for row := range sc.Rows {
		for col := range sc.Cols {
			c := sc.At(row, col)
			if c.Hidden || c.Attribute || c.Input || !unicode.IsPrint(c.Rune) {
				runes[col] = ' '
			} else {
				runes[col] = c.Rune
			}
		}
		line := string(runes)
		at := func(i int) int { return utf8.RuneCountInString(line[:i]) }
		var urls [][]int
		for _, m := range urlPattern.FindAllStringIndex(line, -1) {
			url := strings.TrimRight(line[m[0]:m[1]], ".,;:)]}")
			urls = append(urls, m)
			out = append(out, Hotspot{Row: row, Col: at(m[0]), End: at(m[0] + len(url)), URL: url})
		}
		for _, m := range emailPattern.FindAllStringIndex(line, -1) {
			if !slices.ContainsFunc(urls, func(u []int) bool { return m[0] < u[1] && m[1] > u[0] }) {
				out = append(out, Hotspot{Row: row, Col: at(m[0]), End: at(m[1]), URL: "mailto:" + line[m[0]:m[1]]})
			}
		}
		legends := legendPattern.FindAllStringSubmatchIndex(line, -1)
		for i, m := range legends {
			start, end := m[2]-1, len(line)
			if i+1 < len(legends) {
				end = legends[i+1][2] - 1
			}
			if gap := strings.Index(line[start:end], "  "); gap >= 0 {
				end = start + gap
			}
			n, _ := strconv.Atoi(line[m[2]:m[3]])
			label := strings.TrimRight(line[start:end], " ")
			out = append(out, Hotspot{Row: row, Col: at(start), End: at(start + len(label)), PF: n})
		}
	}
	return out
}

// commandLine returns where the command line holding the cursor starts, or
// why there is none.
func commandLine(sc kalium5250.Screen) (int, string) {
	const elsewhere = "Put the cursor on a command line (after ===>) first"
	switch {
	case sc.Lock != kalium5250.Unlocked:
		return 0, i18n.T("The keyboard is locked")
	case sc.Cursor >= len(sc.Cells) || !sc.Cells[sc.Cursor].Input:
		return 0, elsewhere
	}
	start := sc.Cursor
	for start > 0 && sc.Cells[start-1].Input && !sc.Cells[start-1].Attribute {
		start--
	}
	var before strings.Builder
	for _, c := range sc.Cells[max(start-20, 0):start] {
		before.WriteRune(max(c.Rune, ' '))
	}
	if !strings.HasSuffix(strings.TrimRight(before.String(), " "), "==>") {
		return 0, elsewhere
	}
	return start, ""
}

// MessagesBlocked says why Display messages cannot run now, or "".
func (t *Terminal) MessagesBlocked() string {
	_, reason := commandLine(t.s.Snapshot())
	return reason
}

// displayMessages runs DSPMSG, but only on a command line: anywhere else it
// would type into the host's data.
func displayMessages(s Session) error {
	sc := s.Snapshot()
	start, reason := commandLine(sc)
	if reason != "" {
		return errNoCommandLine
	}
	for _, step := range []func() error{
		func() error { return s.SetCursor(start/sc.Cols, start%sc.Cols) },
		s.EraseEOF,
		func() error { return s.Type("DSPMSG") },
		s.Enter,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	return nil
}

// Sum adds the numbers of text, whose digits are separated by decimal and
// group as in View. A number may end in "-". count numbers were added;
// skipped words were not numbers.
func Sum(text, decimal, group string) (total string, count, skipped int) {
	if decimal == "" {
		decimal = "."
	}
	point := regexp.QuoteMeta(decimal)
	whole := `\d+`
	if group != "" {
		whole = `(?:\d{1,3}(?:` + regexp.QuoteMeta(group) + `\d{3})+|\d+)`
	}
	number := regexp.MustCompile(`^[-+]?(?:` + whole + `(?:` + point + `\d*)?|` + point + `\d+)-?$`)
	words := strings.Fields
	if group == " " { // columns are then two or more spaces apart
		gap := regexp.MustCompile(`\s{2,}|\n`)
		words = func(s string) []string { return gap.Split(strings.TrimSpace(s), -1) }
	}
	sum, places := new(big.Rat), 0
	for _, word := range words(text) {
		word = strings.TrimSpace(word)
		if word == "" {
			continue
		}
		signs := strings.Count(word, "-") + strings.Count(word, "+")
		if !number.MatchString(word) || signs > 1 {
			skipped++
			continue
		}
		plain := strings.Trim(word, "+-")
		if group != "" {
			plain = strings.ReplaceAll(plain, group, "")
		}
		plain = strings.Replace(plain, decimal, ".", 1)
		if i := strings.IndexByte(plain, '.'); i >= 0 {
			places = max(places, len(plain)-i-1)
		}
		n, ok := new(big.Rat).SetString("0" + strings.TrimSuffix(plain, "."))
		if !ok {
			skipped++
			continue
		}
		if strings.Contains(word, "-") {
			n.Neg(n)
		}
		sum.Add(sum, n)
		count++
	}
	total = sum.FloatString(places)
	sign := ""
	if strings.HasPrefix(total, "-") {
		sign, total = "-", total[1:]
	}
	digits, fraction, _ := strings.Cut(total, ".")
	if group != "" {
		for i := len(digits) - 3; i > 0; i -= 3 {
			digits = digits[:i] + group + digits[i:]
		}
	}
	if fraction != "" {
		digits += decimal + fraction
	}
	return sign + digits, count, skipped
}

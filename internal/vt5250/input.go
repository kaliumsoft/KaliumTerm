package vt5250

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

const (
	escDelay = 50 * time.Millisecond // wait for the rest of an escape sequence
	maxKey   = 64 << 10
	pasteEnd = "\x1b[201~"

	ideographicSpace = '\u3000' // full-width, and not unicode.IsPrint
)

type pasteState struct {
	paste bool
	cr    bool   // the last pasted byte was a carriage return
	text  []rune // buffered up to the end marker; a new line is '\n'
	left  int    // characters the paste may still buffer
	over  bool   // there were more
	drop  bool   // the paste stopped a macro instead
}

// Do performs the named action, between keys typed in the terminal. Field
// errors show in the status line.
func (t *Terminal) Do(name string) {
	select {
	case <-t.s.Done():
		return
	default:
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.copied = false
	t.setPasteStopped(false)
	t.setPrefix(false)
	t.act(Step{Action: name})
}

// act performs what the user did, unless it stopped a macro instead.
func (t *Terminal) act(step Step) {
	// The app's actions touch no screen: they are not recorded, and input
	// typed in another session does not run them here.
	if a, ok := action(step.Action); ok && a.do == nil {
		if !t.copied {
			t.emit(Event{Action: a.Name})
		}
		return
	}
	t.clearSelection()
	if !t.CancelPlay() {
		if errors.Is(t.perform(step), errNoCommandLine) {
			t.emit(Event{Action: step.Action})
		}
	}
}

// binding is what the named key does.
func (t *Terminal) binding(key string) string {
	if t.Library != nil {
		return t.Library.Binding(key)
	}
	return DefaultKeys()[key]
}

// press handles a key by name, as "Shift+F1" or "Alt+R".
func (t *Terminal) press(key string) {
	prefix := t.setPrefix(false)
	if prefix && strings.HasPrefix(key, "F") { // the prefix adds 12
		key = "Shift+" + key
	}
	switch b := t.binding(key); {
	case b == "":
	case b == prefixAction:
		if !prefix {
			t.setPrefix(true)
		}
	case strings.HasPrefix(b, MacroBinding):
		if !t.CancelPlay() && !t.copied {
			t.Play(strings.TrimPrefix(b, MacroBinding))
		}
	default:
		t.act(Step{Action: b})
	}
}

// altKey names Alt with r.
func altKey(r rune) string {
	switch {
	case r == ' ':
		return "Alt+Space"
	case unicode.IsUpper(r):
		return "Alt+Shift+" + string(r)
	}
	return "Alt+" + string(unicode.ToUpper(r))
}

// controlName names the key that sends the control byte c.
func controlName(c byte) string {
	switch {
	case c == 0:
		return "Ctrl+Space"
	case c <= 26:
		return "Ctrl+" + string(rune('A'+c-1))
	}
	return "Ctrl+" + string(rune('@'+c)) // \ ] ^ _
}

// typeRune types r. A single-byte code page has no full-width space: it gets
// a plain one.
func (t *Terminal) typeRune(r rune) error {
	err := t.s.Type(string(r))
	if r == ideographicSpace && errors.Is(err, kalium5250.ErrUnmappable) {
		err = t.s.Type(" ")
	}
	return err
}

// click moves the cursor and, on a choice of a selection field, selects it, or
// toggles it where several can be selected.
func (t *Terminal) click(row, col int) {
	if t.perform(Step{Action: stepCursor, Row: row, Col: col}) != nil {
		return
	}
	for _, f := range t.s.Snapshot().Selections {
		for _, c := range f.Choices {
			if c.Cursor && c.Row == row && col >= c.Col && col < c.Col+c.Width {
				key := "/" // selects, never deselects
				if f.Kind.Multiple() {
					key = " "
				}
				_ = t.perform(Step{Action: stepType, Text: key})
				return
			}
		}
	}
}

// Write handles keys, pastes and mouse reports from the terminal. Sequences may
// be split across calls. It blocks at most as long as a network write.
func (t *Terminal) Write(p []byte) (int, error) { return t.write(p, false) }

// WriteCopied is Write for what was typed in another session.
func (t *Terminal) WriteCopied(p []byte) (int, error) { return t.write(p, true) }

func (t *Terminal) write(p []byte, copied bool) (int, error) {
	select {
	case <-t.s.Done():
		return 0, io.ErrClosedPipe
	default:
	}
	t.wmu.Lock()
	defer t.wmu.Unlock()
	t.gen++
	t.copied = copied
	if t.esc != nil {
		t.esc.Stop()
	}
	t.in = append(t.in, p...)
	for len(t.in) > 0 {
		n := t.key(t.in)
		if n == 0 {
			break
		}
		t.in = t.in[n:]
	}
	if len(t.in) > maxKey {
		t.in = nil
	}
	if len(t.in) > 0 && !t.paste {
		gen := t.gen
		t.esc = time.AfterFunc(escDelay, func() { t.timeout(gen) })
	}
	return len(p), nil
}

// timeout resolves an incomplete key: a lone Esc is Reset, anything else is dropped.
func (t *Terminal) timeout(gen uint64) {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if gen != t.gen {
		return
	}
	if string(t.in) == "\x1b" {
		t.press("Esc")
	}
	t.in = nil
}

func (t *Terminal) setPrefix(on bool) (was bool) {
	t.mu.Lock()
	was, t.prefix = t.prefix, on
	t.mu.Unlock()
	if was != on {
		t.invalidate()
	}
	return was
}

func (t *Terminal) prefixed() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.prefix
}

func (t *Terminal) setPasteStopped(on bool) {
	t.mu.Lock()
	was := t.pasteStopped
	t.pasteStopped = on
	t.mu.Unlock()
	if was != on {
		t.invalidate()
	}
}

// key handles the first key in b and returns its length, or 0 if it is incomplete.
func (t *Terminal) key(b []byte) int {
	if t.paste {
		return t.pasted(b)
	}
	t.setPasteStopped(false)
	switch c := b[0]; {
	case c == 0x1b:
		return t.escape(b)
	case c == '\r':
		t.press("Enter")
	case c == '\t':
		t.press("Tab")
	case c == 0x7f || c == 0x08:
		t.press("Backspace")
	case c < 0x20:
		t.press(controlName(c))
	default:
		if !utf8.FullRune(b) {
			return 0
		}
		r, n := utf8.DecodeRune(b)
		switch {
		case t.prefixed():
			t.press(altKey(r))
		case r != utf8.RuneError && (unicode.IsPrint(r) || r == ideographicSpace):
			t.act(Step{Action: stepType, Text: string(r)})
		}
		return n
	}
	return 1
}

// escape handles a sequence starting with Esc.
func (t *Terminal) escape(b []byte) int {
	if len(b) < 2 {
		return 0
	}
	switch c := b[1]; c {
	case '[':
		for i := 2; i < len(b); i++ {
			switch {
			case b[i] >= 0x40 && b[i] <= 0x7e:
				t.csi(string(b[2:i]), b[i])
				return i + 1
			case b[i] < 0x20 || b[i] > 0x3f: // malformed: drop what came before
				return i
			}
		}
		return 0
	case 'O':
		if len(b) < 3 {
			return 0
		}
		if b[2] < 0x40 {
			return 2
		}
		t.ss3(b[2])
		return 3
	case ']', 'P', '_', '^': // control strings are replies; skip them
		for i := 2; i < len(b); i++ {
			if b[i] == '\a' {
				return i + 1
			}
			if b[i] == '\\' && b[i-1] == 0x1b {
				return i + 1
			}
		}
		return 0
	default:
		if c < 0x20 || c == 0x7f { // Esc, then another key
			t.press("Esc")
			return 1
		}
		if !utf8.FullRune(b[1:]) {
			return 0
		}
		r, n := utf8.DecodeRune(b[1:])
		t.press(altKey(r))
		return 1 + n
	}
}

// cursorKeys are the final letters shared by CSI and SS3 keys.
var cursorKeys = map[byte]string{'A': "Up", 'B': "Down", 'C': "Right", 'D': "Left", 'H': "Home", 'F': "End"}

// editKeys maps CSI n~ numbers to keys.
var editKeys = map[int]string{
	1: "Home", 7: "Home", 2: "Insert", 3: "Delete",
	4: "End", 8: "End", 5: "PgUp", 6: "PgDn",
}

// fKeys maps CSI n~ numbers to function key numbers.
var fKeys = map[int]int{11: 1, 12: 2, 13: 3, 14: 4, 15: 5, 17: 6, 18: 7, 19: 8, 20: 9, 21: 10, 23: 11, 24: 12}

// modified names key with the modifiers of an xterm parameter, or "" for
// one the app keeps.
func modified(mod int, key string) string {
	bits := max(mod-1, 0)
	if bits > 7 || key == "" {
		return ""
	}
	if bits&1 != 0 {
		key = "Shift+" + key
	}
	if bits&2 != 0 {
		key = "Alt+" + key
	}
	if bits&4 != 0 {
		key = "Ctrl+" + key
	}
	return key
}

// named presses key, if the sequence named one.
func (t *Terminal) named(key string) {
	if key != "" {
		t.press(key)
	}
}

func (t *Terminal) ss3(final byte) {
	switch {
	case final >= 'P' && final <= 'S':
		t.press(fmt.Sprintf("F%d", final-'P'+1))
	case final == 'M': // keypad Enter
		t.press("Enter")
	case cursorKeys[final] != "":
		t.press(cursorKeys[final])
	}
}

func (t *Terminal) csi(params string, final byte) {
	if strings.HasPrefix(params, "<") { // SGR mouse: button;column;row
		if p := numbers(params[1:]); len(p) == 3 {
			t.pointer(p[0], p[2]-1, p[1]-1, final)
		}
		return
	}
	p := numbers(params)
	if p == nil {
		return
	}
	for len(p) < 3 {
		p = append(p, 0)
	}
	n, mod := p[0], p[1] // mod: 0 or 1 none, 2 shift
	switch {
	case final == 'Z':
		t.press("Shift+Tab")
	case final == 'u' && n == 13 && mod > 1: // modified Enter, kitty form
		t.named(modified(mod, "Enter"))
	case final == '~' && n == 27: // modified key, xterm form
		switch p[2] {
		case 13:
			t.named(modified(max(mod, 2), "Enter"))
		case 9:
			t.named(modified(mod, "Tab"))
		}
	case final == '~' && n == 200:
		t.setPrefix(false)
		sc := t.s.Snapshot()
		t.pasteState = pasteState{paste: true, left: len(sc.Cells), drop: t.CancelPlay()}
	case final == '~' && fKeys[n] != 0:
		t.named(modified(mod, fmt.Sprintf("F%d", fKeys[n])))
	case final >= 'P' && final <= 'S' && n <= 1:
		t.named(modified(mod, fmt.Sprintf("F%d", final-'P'+1)))
	case final == '~':
		t.named(modified(mod, editKeys[n]))
	case cursorKeys[final] != "" && n <= 1:
		t.named(modified(mod, cursorKeys[final]))
	}
}

// numbers parses semicolon-separated parameters; empty ones are 0. It returns
// nil if anything else is present.
func numbers(s string) []int {
	var out []int
	for f := range strings.SplitSeq(s, ";") {
		n := 0
		if f != "" {
			var err error
			if n, err = strconv.Atoi(f); err != nil {
				return nil
			}
		}
		out = append(out, n)
	}
	return out
}

// pasted buffers bracketed-paste text up to the end marker, then enters it.
func (t *Terminal) pasted(b []byte) int {
	end := bytes.Index(b, []byte(pasteEnd))
	text := b
	if end >= 0 {
		text = b[:end]
	} else {
		// Hold back a partial end marker.
		for n := min(len(b), len(pasteEnd)-1); n > 0; n-- {
			if bytes.HasPrefix([]byte(pasteEnd), b[len(b)-n:]) {
				text = b[:len(b)-n]
				break
			}
		}
	}
	used := 0
	for used < len(text) {
		if end < 0 && !utf8.FullRune(text[used:]) {
			break
		}
		r, n := utf8.DecodeRune(text[used:])
		used += n
		t.pasteRune(r)
	}
	if end >= 0 {
		t.paste = false
		if !t.drop && !t.CancelPlay() {
			t.enterPaste(string(t.text))
			if t.over {
				t.setPasteStopped(true)
			}
		}
		t.text = nil
		return end + len(pasteEnd)
	}
	return used
}

func (t *Terminal) pasteRune(r rune) {
	cr := t.cr
	t.cr = r == '\r'
	switch {
	case r == '\r', r == '\n' && !cr:
		r = '\n'
	case r == '\t':
	case r == ideographicSpace && t.DBCS:
	case r == ideographicSpace, unicode.Is(unicode.Zs, r):
		r = ' '
	case !unicode.IsPrint(r), r == utf8.RuneError:
		return
	}
	if t.left <= 0 {
		t.over = true
		return
	}
	t.left--
	t.text = append(t.text, r)
}

// enterPaste types and moves between fields, and never sends Enter. A tab or
// new line after text that filled its field is already done if Paste moved on.
func (t *Terminal) enterPaste(text string) {
	filled, newRow := false, false
	for text != "" {
		n := strings.IndexAny(text, "\t\n")
		var err error
		switch {
		case n == 0:
			n = 1
			if tab := text[0] == '\t'; !filled || !tab && !newRow {
				name := "newline"
				if tab {
					name = "tab"
				}
				err = t.perform(Step{Action: name})
			}
			filled = false
		default:
			if n < 0 {
				n = len(text)
			}
			err = t.perform(Step{Action: stepPaste, Text: text[:n]})
			filled, newRow = movedOn(t.s.Snapshot())
		}
		if err != nil {
			// Text left over after the last field locks nothing.
			if errors.Is(err, kalium5250.ErrProtected) && t.s.Snapshot().Lock == kalium5250.Unlocked {
				t.setPasteStopped(true)
			}
			return
		}
		text = text[n:]
	}
}

// movedOn reports, after a paste, whether the cursor is at the start of the
// field after a filled one, and whether that is on another row.
func movedOn(sc kalium5250.Screen) (moved, newRow bool) {
	input := func(i int) bool { return sc.Cells[i].Input && !sc.Cells[i].Attribute }
	at, n := sc.Cursor, len(sc.Cells)
	if at >= n || !input(at) || at > 0 && input(at-1) {
		return false, false
	}
	for i := 1; i < n; i++ {
		if p := (at - i + n) % n; input(p) {
			return true, p/sc.Cols != at/sc.Cols
		}
	}
	return true, false
}

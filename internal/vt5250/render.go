package vt5250

import (
	"fmt"
	"math"
	"strings"
	"unicode"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

const (
	// Alternate screen, no autowrap, SGR mouse with drags, bracketed paste.
	setup    = "\x1b[?1049h\x1b[?7l\x1b[?1000h\x1b[?1002h\x1b[?1006h\x1b[?2004h"
	teardown = "\x1b[?2004l\x1b[?1006l\x1b[?1002l\x1b[?1000l\x1b[0m\x1b[?7h\x1b[?25h\x1b[?1049l"
	// The 5250 background is black, whatever the terminal theme.
	plain = "\x1b[0;40m"
)

// SGR foreground codes by 5250 color.
var sgrColors = [...]int{
	kalium5250.ColorGreen: 92, kalium5250.ColorWhite: 97, kalium5250.ColorRed: 91, kalium5250.ColorBlue: 94,
	kalium5250.ColorPink: 95, kalium5250.ColorTurquoise: 96, kalium5250.ColorYellow: 93,
}

func style(c kalium5250.Cell) string {
	if c.Attribute || c.Hidden {
		return plain
	}
	s := fmt.Sprintf("\x1b[0;%d;40", sgrColors[c.Color])
	if c.Underline {
		s += ";4"
	}
	if c.Blink {
		s += ";5"
	}
	if c.Reverse {
		s += ";7"
	}
	return s + "m"
}

func (t *Terminal) status(sc kalium5250.Screen, prefix, pasteStopped bool) string {
	lock, ins, pre, msg := "", "", "", ""
	switch {
	case sc.Lock == kalium5250.LockSystem:
		lock = "X SYSTEM"
	case sc.Lock == kalium5250.LockDBCS:
		lock = "X WRONG WIDTH"
	case sc.Lock != kalium5250.Unlocked:
		lock = "X " + strings.ToUpper(sc.Lock.String())
	case pasteStopped:
		lock = "X PASTE STOPPED"
	}
	if sc.Insert {
		ins = "INSERT"
	}
	if prefix {
		pre = "^A"
	}
	if sc.MessageWaiting {
		msg = " MSG"
	}
	return fmt.Sprintf("5250 %-17s %-6s %-2s %02d/%03d%s", lock, ins, pre, sc.Cursor/sc.Cols+1, sc.Cursor%sc.Cols+1, msg)
}

// render draws the whole screen as one synchronized update.
func (t *Terminal) render() []byte {
	sc := t.s.Snapshot()
	t.mu.Lock()
	rows, cols, prefix, pasteStopped := t.rows, t.cols, t.prefix, t.pasteStopped
	t.mu.Unlock()
	if rows == 0 {
		rows = math.MaxInt
	}
	if cols == 0 {
		cols = math.MaxInt
	}

	var out []byte
	if !t.started {
		t.started = true
		out = append(out, setup...)
	}
	out = append(out, "\x1b[?2026h\x1b[?25l"...)
	width := min(sc.Cols, cols)
	view := t.view()
	selected, selecting := t.Selected()
	hot := map[int]bool{}
	if !view.NoHotspots {
		for _, h := range Hotspots(sc) {
			for col := h.Col; col < h.End; col++ {
				hot[h.Row*sc.Cols+col] = true
			}
		}
	}
	cursorRow, cursorCol := sc.Cursor/sc.Cols, sc.Cursor%sc.Cols
	// Erasing after a full-width line would remove its last character.
	eraseLine := func(used int) {
		out = append(out, plain...)
		if used < cols {
			out = append(out, "\x1b[K"...)
		}
	}
	for row := range min(sc.Rows, rows) {
		out = fmt.Appendf(out, "\x1b[%d;1H", row+1)
		last := ""
		for col := range width {
			c := sc.At(row, col)
			if c.DBCS == kalium5250.DBCSTrail && col > 0 && sc.At(row, col-1).DBCS == kalium5250.DBCSLead {
				continue
			}
			if c.DBCS == kalium5250.DBCSLead && (col+1 >= width || sc.At(row, col+1).DBCS != kalium5250.DBCSTrail) {
				c.DBCS = kalium5250.SingleByte // half of it is clipped
				c.Rune = ' '
			}
			extra := ""
			if view.Crosshair && (row == cursorRow || col == cursorCol) {
				extra += ";48;5;238"
			}
			if view.Ruler && row == cursorRow || hot[row*sc.Cols+col] {
				extra += ";4"
			}
			if selecting && selected.has(row, col) {
				extra += ";48;5;25" // a background of its own, as reverse video is taken
			}
			s := style(c)
			if extra != "" {
				s = strings.TrimSuffix(s, "m") + extra + "m"
			}
			if s != last {
				out, last = append(out, s...), s
			}
			r := c.Rune
			if c.Hidden || !unicode.IsPrint(r) { // never pass anything else to the terminal
				r = ' '
			}
			// Only the column separator attributes are turquoise or yellow
			// without an underline.
			if view.Separators && r == ' ' && !c.Attribute && !c.Hidden && !c.Underline && c.DBCS == kalium5250.SingleByte &&
				(c.Color == kalium5250.ColorTurquoise || c.Color == kalium5250.ColorYellow) {
				r = '·'
			}
			if c.DBCS == kalium5250.DBCSLead {
				// The rune may be narrow to the terminal, as a double-byte
				// space: blank both cells first.
				out = append(out, "  \x1b[2D"...)
			}
			out = append(out, string(r)...)
			if c.DBCS == kalium5250.DBCSLead && col+2 < width {
				out = fmt.Appendf(out, "\x1b[%d;%dH", row+1, col+3)
			}
		}
		eraseLine(width)
	}
	if rows > sc.Rows {
		line := t.status(sc, prefix, pasteStopped)
		if m := t.State(); m.Playing != "" {
			line += fmt.Sprintf(" MACRO %d/%d", m.Step, m.Total)
		} else if m.Recording {
			line += " REC"
		}
		line = line[:min(len(line), cols)]
		out = fmt.Appendf(out, "\x1b[%d;1H%s%s", sc.Rows+1, plain, line)
		eraseLine(len(line))
		if rows > sc.Rows+1 {
			out = fmt.Appendf(out, "\x1b[%d;1H\x1b[J", sc.Rows+2)
		}
	}
	if row, col := sc.Cursor/sc.Cols, sc.Cursor%sc.Cols; row < rows && col < cols {
		out = fmt.Appendf(out, "\x1b[%d;%dH\x1b[?25h", row+1, col+1)
	}
	out = append(out, "\x1b[?2026l"...)
	if sc.Alarms > t.alarms {
		out = append(out, '\a')
	}
	t.alarms = sc.Alarms
	return out
}

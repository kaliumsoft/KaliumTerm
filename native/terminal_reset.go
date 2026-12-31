package native

import (
	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/internal/vt5250"
)

// resetModes puts back the defaults of what a program may leave on when it
// is killed. It is not a full reset (RIS), which would clear the scrollback.
// Mode 9001 stays: Windows ConPTY asks for it once, not the killed program.
const resetModes = "\x18" + // end a sequence cut short
	"\x1b[=0;1u\x1b[>4;0m" + // kitty keyboard and modifyOtherKeys, of this screen
	"\x1b[?9;1000;1001;1002;1003;1004;1005;1006;1015;1016l" + // mouse and focus reports
	"\x1b[?1007h" + // the wheel scrolls full-screen programs, the default
	"\x1b[?2004;2026;2031;2048;5522l" + // paste, held output and other reports
	"\x1b[?1l\x1b>\x1b[4;20l\x1b[?5;45l\x1b[?7h" + // cursor keys, keypad, insert, video, wrap
	"\x1b7\x1b[?6;69l\x1b[r\x1b8" + // origin and margins, the cursor staying put
	"\x1b[0m\x1b(B\x1b)B\x0f\x1b]8;;\x1b\\" + // attributes, character sets, hyperlink
	"\x1b]104\x1b\\\x1b]110\x1b\\\x1b]111\x1b\\\x1b]112\x1b\\" + // colors
	"\x1b[?12l\x1b[0 q\x1b[?25h" // cursor shape and visibility

// resetTerminal resets the emulator of one pane. It sends the program nothing.
func resetTerminal(term *terminal.Terminal) {
	// Only on the alternate screen: elsewhere 1049l moves the cursor to
	// where it was last saved. Its keyboard flags are reset on both screens.
	if _, alt := term.CursorRow(); alt {
		term.Feed([]byte(resetModes + "\x1b[?1049l"))
	}
	term.Feed([]byte(resetModes))
}

// resetItem adds Reset terminal to a menu of t's.
func resetItem(m *ui.Menu, t *tab) {
	switch t.s.input.(type) {
	case *vt5250.Terminal, *mainframeTerminal, printerInput:
		// The emulator only draws their screens: it has no modes to reset.
	default:
		m.Item(i18n.T("Reset terminal")).OnClick(func() {
			if t.term != nil {
				resetTerminal(t.term)
			}
		})
	}
}

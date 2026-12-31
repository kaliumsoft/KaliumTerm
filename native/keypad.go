package native

import (
	"cmp"
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/internal/vt5250"
)

func (a *nativeApp) mainframeKeypad(t *tab) {
	// Reserve the keypad's height before the terminal takes the remaining space.
	ui.Column().Label("3270 keypad").Style(s.Height(160), s.NoShrink(true), s.Width(s.Fill), s.Overflow(s.ScrollX),
		s.Padding(8), s.Gap(4), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		button := func(name, label, sequence string, width float32) {
			if name == "" { // a gap in a row
				ui.Column().Style(s.Width(width), s.NoShrink(true))
				return
			}
			ui.Button(name).Label(label).Tooltip(func() string {
				if t.closed.Get() {
					return "The session has ended; reconnect to use the keypad"
				}
				return label
			}).Style(s.Width(width), s.Height(28), s.Padding(0), s.FontSize(11), s.NoShrink(true)).
				Disabled(t.closed).OnClick(func() {
				a.show(t.id)
				go func() {
					if err := t.s.writeInput([]byte(sequence)); err != nil {
						a.update(func() { a.report(err) })
					}
				}()
			})
		}
		// Laid out as x3270's integral keypad: the function and editing keys,
		// and beside them the attention keys over the cursor keys.
		type key struct{ name, label, sequence string }
		row := func(width float32, keys ...key) {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for _, k := range keys {
					button(k.name, k.label, k.sequence, width)
				}
			})
		}
		block := func(fn func()) {
			ui.Column().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(fn)
		}
		ui.Row().Style(s.Gap(16), s.NoShrink(true)).Children(func() {
			block(func() {
				for _, start := range []int{13, 1} {
					var keys []key
					for n := start; n < start+12; n++ {
						keys = append(keys, key{fmt.Sprintf("PF%d", n), fmt.Sprintf("Program function %d", n), pfKeySequence(n)})
					}
					row(48, keys...)
				}
				// Eight keys as wide together as the twelve PF keys.
				row(74, key{"Clear", "Clear", "\x1bc"}, key{"Insert", "Toggle insert mode", "\x1b[2~"},
					key{"Erase EOF", "Erase to end of field", "\x1b[F"}, key{"Dup", "Duplicate character", "\x1bd"},
					key{"Sys Req", "System request", "\x1bs"}, key{"Attn", "Attention", "\x1ba"},
					key{"⇤", "Previous field", "\x1b[Z"}, key{"↵", "New line", "\n"})
				row(74, key{"Reset", "Reset", "\x1br"}, key{"Delete", "Delete character", "\x1b[3~"},
					key{"Erase Input", "Erase input", "\x1be"}, key{"Field Mark", "Insert field mark", "\x1bf"},
					key{"Cursor Select", "Select field at cursor", "\x1bl"}, key{"Compose", "Compose a character", "\x1bo"},
					key{"⇥", "Next field", "\t"}, key{"Enter", "Enter", "\r"})
			})
			block(func() {
				row(48, key{"PA1", "Program attention 1", "\x1b1"}, key{"PA2", "Program attention 2", "\x1b2"},
					key{"PA3", "Program attention 3", "\x1b3"})
				row(48, key{"↑", "Cursor up", "\x1b[A"})
				row(48, key{"←", "Cursor left", "\x1b[D"}, key{"↖", "First input field", "\x1b[H"}, key{"→", "Cursor right", "\x1b[C"})
				// x3270 has no Backspace key here; it takes the free corner.
				row(48, key{"⌫", "Backspace", "\x7f"}, key{"↓", "Cursor down", "\x1b[B"}, key{"", "", ""})
			})
			// Word keys, beside the cursor keys: a fifth row would not fit the height.
			block(func() {
				row(74, key{"Prev Word", "Previous word", "\x1bb"})
				row(74, key{"Next Word", "Next word", "\x1bw"})
				row(74, key{"Del Word", "Delete word", "\x1bx"})
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					transfer := ui.Button("IND$FILE…").Label("IND$FILE transfer…").Tooltip(func() string {
						return cmp.Or(transferBlocked(t), "Upload or download a file")
					}).Style(s.Width(74), s.Height(28), s.Padding(0), s.FontSize(11), s.NoShrink(true)).
						Disabled(func() bool { return transferBlocked(t) != "" })
					transfer.OnClick(func() {
						a.show(t.id)
						a.openTransfer(t)
					})
					ui.Button("Files…").Label("Host files (TSO)…").Tooltip(func() string {
						if t.closed.Get() {
							return "The session has ended; reconnect to see host files"
						}
						return "Datasets and members of a TSO session"
					}).Style(s.Width(74), s.Height(28), s.Padding(0), s.FontSize(11), s.NoShrink(true)).
						Disabled(t.closed).OnClick(func() {
						a.show(t.id)
						a.openHostFiles(t)
					})
				})
			})
		})
	})
}

// midrangeKey is a button of the 5250 keypad.
type midrangeKey struct{ name, label, action string }

// midrangeKeys are the rows of the 5250 keypad: the four of the function and
// editing keys, then the four of the attention and cursor keys.
var midrangeKeys = func() (rows [8][]midrangeKey) {
	for i, start := range []int{13, 1} {
		for n := start; n < start+12; n++ {
			rows[i] = append(rows[i], midrangeKey{fmt.Sprintf("F%d", n), fmt.Sprintf("Command function %d", n), fmt.Sprintf("f%d", n)})
		}
	}
	rows[2] = []midrangeKey{{"Clear", "Clear", "clear"}, {"Help", "Help", "help"},
		{"Sys Req", "System request", "sysreq"}, {"Attn", "Attention", "attn"},
		{"Reset", "Reset", "reset"}, {"Print", "Print", "print"},
		// The host rolls the text up to page down.
		{"Roll Up", "Roll up (page down)", "roll-up"}, {"Roll Down", "Roll down (page up)", "roll-down"},
		{"Roll Left", "Roll left", "roll-left"}, {"Roll Right", "Roll right", "roll-right"},
		{"⇤", "Back tab", "backtab"}, {"↵", "New line", "newline"}}
	rows[3] = []midrangeKey{{"Field Exit", "Field exit", "field-exit"}, {"Field −", "Field minus", "field-minus"},
		{"Dup", "Duplicate", "dup"}, {"Erase EOF", "Erase to end of field", "erase-eof"},
		{"Erase Input", "Erase input", "erase-input"}, {"Insert", "Toggle insert mode", "insert"},
		{"Delete", "Delete character", "delete"}, {"⌫", "Backspace", "backspace"},
		{"⇥", "Next field", "tab"}, {"Enter", "Enter", "enter"}}
	for n := 1; n <= 3; n++ {
		rows[4] = append(rows[4], midrangeKey{fmt.Sprintf("PA%d", n), fmt.Sprintf("Program attention %d", n), fmt.Sprintf("pa%d", n)})
	}
	rows[5] = []midrangeKey{{"⇠W", "Previous word", "prev-word"}, {"↑", "Cursor up", "up"}, {"W⇢", "Next word", "next-word"}}
	rows[6] = []midrangeKey{{"←", "Cursor left", "left"}, {"↖", "First input field", "home"}, {"→", "Cursor right", "right"}}
	rows[7] = []midrangeKey{{"↓", "Cursor down", "down"}}
	return rows
}()

// midrangeKeypad is the 5250 keypad, laid out as the 3270 one.
func (a *nativeApp) midrangeKeypad(t *tab, terminal *vt5250.Terminal) {
	ui.Column().Label("5250 keypad").Style(s.Height(160), s.NoShrink(true), s.Width(s.Fill), s.Overflow(s.ScrollX),
		s.Padding(8), s.Gap(4), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		row := func(width float32, keys []midrangeKey) {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for _, k := range keys {
					ui.Show(func() bool {
						a.settings.midrange.version.Get() // changed in the settings
						return !slices.Contains(a.w.View().HiddenKeys, k.action)
					}, func() {
						ui.Button(k.name).Label(k.label).Tooltip(func() string {
							if t.closed.Get() {
								return "The session has ended; reconnect to use the keypad"
							}
							return k.label
						}).Style(s.Width(width), s.Height(28), s.Padding(0), s.FontSize(11), s.NoShrink(true)).
							Disabled(t.closed).OnClick(func() {
							a.show(t.id)
							go terminal.Do(k.action) // a send may block
						})
					})
				}
			})
		}
		block := func(fn func()) {
			ui.Column().Style(s.Gap(4), s.NoShrink(true), s.Align(s.Center)).Children(fn)
		}
		ui.Row().Style(s.Gap(16), s.NoShrink(true)).Children(func() {
			block(func() {
				row(48, midrangeKeys[0])
				row(48, midrangeKeys[1])
				row(66, midrangeKeys[2])
				row(66, midrangeKeys[3])
			})
			block(func() {
				for _, keys := range midrangeKeys[4:] {
					row(48, keys)
				}
			})
		})
	})
}

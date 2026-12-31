package native

import (
	"cmp"
	"fmt"
	"slices"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/internal/vt5250"
)

func (a *nativeApp) mainframeKeypad(t *tab) {
	// Reserve the keypad's height before the terminal takes the remaining space.
	ui.Column().Label(i18n.T("3270 keypad")).Style(s.Height(160), s.NoShrink(true), s.Width(s.Fill), s.Overflow(s.ScrollX),
		s.Padding(8), s.Gap(4), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		button := func(name, label, sequence string, width float32) {
			if name == "" { // a gap in a row
				ui.Column().Style(s.Width(width), s.NoShrink(true))
				return
			}
			ui.Button(name).Label(label).Tooltip(func() string {
				if t.closed.Get() {
					return i18n.T("The session has ended; reconnect to use the keypad")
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
					button(k.name, i18n.T(k.label), k.sequence, width)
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
						keys = append(keys, key{fmt.Sprintf("PF%d", n), i18n.T("Program function %d", n), pfKeySequence(n)})
					}
					row(48, keys...)
				}
				// Eight keys as wide together as the twelve PF keys.
				row(74, key{"Clear", i18n.K("Clear"), "\x1bc"}, key{"Insert", i18n.K("Toggle insert mode"), "\x1b[2~"},
					key{"Erase EOF", i18n.K("Erase to end of field"), "\x1b[F"}, key{"Dup", i18n.K("Duplicate character"), "\x1bd"},
					key{"Sys Req", i18n.K("System request"), "\x1bs"}, key{"Attn", i18n.K("Attention"), "\x1ba"},
					key{"⇤", i18n.K("Previous field"), "\x1b[Z"}, key{"↵", i18n.K("New line"), "\n"})
				row(74, key{"Reset", i18n.K("Reset"), "\x1br"}, key{"Delete", i18n.K("Delete character"), "\x1b[3~"},
					key{"Erase Input", i18n.K("Erase input"), "\x1be"}, key{"Field Mark", i18n.K("Insert field mark"), "\x1bf"},
					key{"Cursor Select", i18n.K("Select field at cursor"), "\x1bl"}, key{"Compose", i18n.K("Compose a character"), "\x1bo"},
					key{"⇥", i18n.K("Next field"), "\t"}, key{"Enter", i18n.K("Enter"), "\r"})
			})
			block(func() {
				row(48, key{"PA1", i18n.K("Program attention 1"), "\x1b1"}, key{"PA2", i18n.K("Program attention 2"), "\x1b2"},
					key{"PA3", i18n.K("Program attention 3"), "\x1b3"})
				row(48, key{"↑", i18n.K("Cursor up"), "\x1b[A"})
				row(48, key{"←", i18n.K("Cursor left"), "\x1b[D"}, key{"↖", i18n.K("First input field"), "\x1b[H"}, key{"→", i18n.K("Cursor right"), "\x1b[C"})
				// x3270 has no Backspace key here; it takes the free corner.
				row(48, key{"⌫", i18n.K("Backspace"), "\x7f"}, key{"↓", i18n.K("Cursor down"), "\x1b[B"}, key{"", "", ""})
			})
			// Word keys, beside the cursor keys: a fifth row would not fit the height.
			block(func() {
				row(74, key{"Prev Word", i18n.K("Previous word"), "\x1bb"})
				row(74, key{"Next Word", i18n.K("Next word"), "\x1bw"})
				row(74, key{"Del Word", i18n.K("Delete word"), "\x1bx"})
				ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
					transfer := ui.Button("IND$FILE…").Label(i18n.T("IND$FILE transfer…")).Tooltip(func() string {
						return cmp.Or(transferBlocked(t), i18n.T("Upload or download a file"))
					}).Style(s.Width(74), s.Height(28), s.Padding(0), s.FontSize(11), s.NoShrink(true)).
						Disabled(func() bool { return transferBlocked(t) != "" })
					transfer.OnClick(func() {
						a.show(t.id)
						a.openTransfer(t)
					})
					ui.Button(i18n.T("Files…")).Label(i18n.T("Host files (TSO)…")).Tooltip(func() string {
						if t.closed.Get() {
							return i18n.T("The session has ended; reconnect to see host files")
						}
						return i18n.T("Datasets and members of a TSO session")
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

// title describes the key; the numbered ones take their action's title.
func (k midrangeKey) title() string {
	if k.label == "" {
		return vt5250.Action{Name: k.action}.Title()
	}
	return i18n.T(k.label)
}

// midrangeKeys are the rows of the 5250 keypad: the four of the function and
// editing keys, then the four of the attention and cursor keys.
var midrangeKeys = func() (rows [8][]midrangeKey) {
	for i, start := range []int{13, 1} {
		for n := start; n < start+12; n++ {
			rows[i] = append(rows[i], midrangeKey{fmt.Sprintf("F%d", n), "", fmt.Sprintf("f%d", n)})
		}
	}
	rows[2] = []midrangeKey{{"Clear", i18n.K("Clear"), "clear"}, {"Help", i18n.K("Help"), "help"},
		{"Sys Req", i18n.K("System request"), "sysreq"}, {"Attn", i18n.K("Attention"), "attn"},
		{"Reset", i18n.K("Reset"), "reset"}, {"Print", i18n.K("Print"), "print"},
		// The host rolls the text up to page down.
		{"Roll Up", i18n.K("Roll up (page down)"), "roll-up"}, {"Roll Down", i18n.K("Roll down (page up)"), "roll-down"},
		{"Roll Left", i18n.K("Roll left"), "roll-left"}, {"Roll Right", i18n.K("Roll right"), "roll-right"},
		{"⇤", i18n.K("Back tab"), "backtab"}, {"↵", i18n.K("New line"), "newline"}}
	rows[3] = []midrangeKey{{"Field Exit", i18n.K("Field exit"), "field-exit"}, {"Field −", i18n.K("Field minus"), "field-minus"},
		{"Dup", i18n.K("Duplicate"), "dup"}, {"Erase EOF", i18n.K("Erase to end of field"), "erase-eof"},
		{"Erase Input", i18n.K("Erase input"), "erase-input"}, {"Insert", i18n.K("Toggle insert mode"), "insert"},
		{"Delete", i18n.K("Delete character"), "delete"}, {"⌫", i18n.K("Backspace"), "backspace"},
		{"⇥", i18n.K("Next field"), "tab"}, {"Enter", i18n.K("Enter"), "enter"}}
	for n := 1; n <= 3; n++ {
		rows[4] = append(rows[4], midrangeKey{fmt.Sprintf("PA%d", n), "", fmt.Sprintf("pa%d", n)})
	}
	rows[5] = []midrangeKey{{"⇠W", i18n.K("Previous word"), "prev-word"}, {"↑", i18n.K("Cursor up"), "up"}, {"W⇢", i18n.K("Next word"), "next-word"}}
	rows[6] = []midrangeKey{{"←", i18n.K("Cursor left"), "left"}, {"↖", i18n.K("First input field"), "home"}, {"→", i18n.K("Cursor right"), "right"}}
	rows[7] = []midrangeKey{{"↓", i18n.K("Cursor down"), "down"}}
	return rows
}()

// midrangeKeypad is the 5250 keypad, laid out as the 3270 one.
func (a *nativeApp) midrangeKeypad(t *tab, terminal *vt5250.Terminal) {
	ui.Column().Label(i18n.T("5250 keypad")).Style(s.Height(160), s.NoShrink(true), s.Width(s.Fill), s.Overflow(s.ScrollX),
		s.Padding(8), s.Gap(4), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		row := func(width float32, keys []midrangeKey) {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for _, k := range keys {
					ui.Show(func() bool {
						a.settings.midrange.version.Get() // changed in the settings
						return !slices.Contains(a.w.View().HiddenKeys, k.action)
					}, func() {
						ui.Button(k.name).Label(k.title()).Tooltip(func() string {
							if t.closed.Get() {
								return i18n.T("The session has ended; reconnect to use the keypad")
							}
							return k.title()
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

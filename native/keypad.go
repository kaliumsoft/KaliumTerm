package native

import (
	"fmt"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func (a *nativeApp) mainframeKeypad(t *tab) {
	// Reserve the keypad's height before the terminal takes the remaining space.
	ui.Column().Label("3270 keypad").Style(s.Height(160), s.NoShrink(true), s.Width(s.Fill), s.Overflow(s.ScrollX),
		s.Padding(8), s.Gap(4), s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border)).Children(func() {
		button := func(name, label, sequence string, width float32) {
			ui.Button(name).Label(label).Tooltip(func() string {
				if t.closed.Get() {
					return "The session has ended; reconnect to use the keypad"
				}
				return label
			}).Style(s.Width(width), s.Height(28), s.Padding(0), s.NoShrink(true)).
				Disabled(t.closed).OnClick(func() {
				a.show(t.id)
				go func() {
					if err := t.s.writeInput([]byte(sequence)); err != nil {
						a.update(func() { a.report(err) })
					}
				}()
			})
		}
		for _, start := range []int{13, 1} {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for key := start; key < start+12; key++ {
					button(fmt.Sprintf("PF%d", key), fmt.Sprintf("Program function %d", key), pfKeySequence(key), 48)
				}
				if start == 13 {
					for key := 1; key <= 3; key++ {
						button(fmt.Sprintf("PA%d", key), fmt.Sprintf("Program attention %d", key), fmt.Sprintf("\x1b%d", key), 48)
					}
				}
			})
		}
		for _, row := range [][]struct{ name, label, sequence string }{
			{{"Clear", "Clear", "\x1bc"}, {"Home", "First input field", "\x1b[H"}, {"Erase EOF", "Erase to end of field", "\x1b[F"},
				{"Sys Req", "System request", "\x1bs"}, {"Attn", "Attention", "\x1ba"}, {"Back Tab", "Previous field", "\x1b[Z"},
				{"Tab", "Next field", "\t"}, {"↑", "Cursor up", "\x1b[A"}, {"Newline", "New line", "\n"}},
			{{"Reset", "Reset", "\x1br"}, {"Insert", "Toggle insert mode", "\x1b[2~"}, {"Erase Input", "Erase input", "\x1be"},
				{"Backspace", "Backspace", "\x7f"}, {"Delete", "Delete character", "\x1b[3~"}, {"←", "Cursor left", "\x1b[D"},
				{"↓", "Cursor down", "\x1b[B"}, {"→", "Cursor right", "\x1b[C"}, {"Enter", "Enter", "\r"}},
			{{"Dup", "Duplicate character", "\x1bd"}, {"Field Mark", "Insert field mark", "\x1bf"},
				{"Cursor Select", "Select field at cursor", "\x1bl"}, {"Compose", "Compose a character", "\x1bo"}},
		} {
			ui.Row().Style(s.Gap(4), s.NoShrink(true)).Children(func() {
				for _, key := range row {
					button(key.name, key.label, key.sequence, 80)
				}
			})
		}
	})
}

package vt5250

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

// fake records the actions; its screen is one input field of width positions
// at the start, and typing moves along it.
type fake struct {
	Session // the actions below are all a test may reach
	sc      kalium5250.Screen
	got     []string
}

func newFake(rows, cols, width int) *fake {
	f := &fake{sc: kalium5250.Screen{Rows: rows, Cols: cols, Cells: make([]kalium5250.Cell, rows*cols)}}
	for i := range f.sc.Cells {
		f.sc.Cells[i] = kalium5250.Cell{Rune: ' ', Input: i < width}
	}
	return f
}

func (f *fake) do(s string) error           { f.got = append(f.got, s); return nil }
func (f *fake) Snapshot() kalium5250.Screen { return f.sc }
func (f *fake) Done() <-chan struct{}       { return nil }
func (f *fake) Type(s string) error         { f.sc.Cursor++; return f.do(s) }
func (f *fake) Paste(s string) (int, error) {
	if room := len(f.sc.Cells) - f.sc.Cursor; len([]rune(s)) > room {
		f.sc.Cursor += room
		_ = f.do(string([]rune(s)[:room]))
		return room, kalium5250.ErrProtected
	}
	f.sc.Cursor += len([]rune(s))
	return len([]rune(s)), f.do(s)
}
func (f *fake) RollLeft() error              { return f.do("RollLeft") }
func (f *fake) RollRight() error             { return f.do("RollRight") }
func (f *fake) NextWord() error              { return f.do("NextWord") }
func (f *fake) PrevWord() error              { return f.do("PrevWord") }
func (f *fake) Enter() error                 { return f.do("Enter") }
func (f *fake) Newline() error               { return f.do("Newline") }
func (f *fake) Tab() error                   { return f.do("Tab") }
func (f *fake) BackTab() error               { return f.do("BackTab") }
func (f *fake) Home() error                  { return f.do("Home") }
func (f *fake) Up() error                    { return f.do("Up") }
func (f *fake) Backspace() error             { return f.do("Backspace") }
func (f *fake) Delete() error                { return f.do("Delete") }
func (f *fake) Insert() error                { return f.do("Insert") }
func (f *fake) PageUp() error                { return f.do("PageUp") }
func (f *fake) PageDown() error              { return f.do("PageDown") }
func (f *fake) Reset() error                 { return f.do("Reset") }
func (f *fake) FieldExit() error             { return f.do("FieldExit") }
func (f *fake) FieldMinus() error            { return f.do("FieldMinus") }
func (f *fake) EraseEOF() error              { return f.do("EraseEOF") }
func (f *fake) Clear() error                 { return f.do("Clear") }
func (f *fake) Attn() error                  { return f.do("Attn") }
func (f *fake) SysReq() error                { return f.do("SysReq") }
func (f *fake) Help() error                  { return f.do("Help") }
func (f *fake) PF(n int) error               { return f.do(fmt.Sprintf("PF%d", n)) }
func (f *fake) SetCursor(row, col int) error { return f.do(fmt.Sprintf("Cursor %d,%d", row, col)) }

func TestKeys(t *testing.T) {
	for in, want := range map[string]string{
		"\r": "Enter", "\x1bOM": "Enter", "\n": "Newline", "\x0e": "Newline", "\t": "Tab", "\x1b[Z": "BackTab",
		"\x1b[H": "Home", "\x1b[A": "Up", "\x7f": "Backspace", "\x1b[3~": "Delete", "\x1b[2~": "Insert",
		"\x1bOP": "PF1", "\x1b[24~": "PF12", "\x1b[1;2P": "PF13", "\x1b[24;2~": "PF24", "\x1b1": "PF1", "\x1b=": "PF12",
		"\x01\x1bOP": "PF13", "\x1b[5~": "PageUp", "\x1b[6~": "PageDown", "\x1br": "Reset",
		"\x18": "FieldExit", "\x0b": "FieldMinus", "\x05": "EraseEOF", "\x1b[F": "EraseEOF",
		"\x0c": "Clear", "\x1bc": "Clear", "\x1ba": "Attn", "\x01a": "Attn", "\x0f": "SysReq", "\x15": "Help",
		"\x1b[<0;3;2M": "Cursor 1,2",
	} {
		f := newFake(24, 80, 0)
		New(f, 25, 80).Write([]byte(in))
		if !slices.Equal(f.got, []string{want}) {
			t.Errorf("%q: got %q, want %s", in, f.got, want)
		}
	}
}

func TestPaste(t *testing.T) {
	f := newFake(24, 80, 80)
	term := New(f, 25, 80)
	for _, part := range []string{"\x1b[200~a\r\nb\t\x1bOP\x1b1\x0c\x1b[2", "4~\x1b[201~"} {
		term.Write([]byte(part))
	}
	want := []string{"a", "Newline", "b", "Tab", "OP1[24~"}
	if !slices.Equal(f.got, want) {
		t.Fatalf("got %q, want %q", f.got, want)
	}

	// Text left over after the last field shows in the status line.
	f = newFake(1, 3, 3)
	term = New(f, 2, 80)
	term.Write([]byte("\x1b[200~abcd\x1b[201~"))
	if !slices.Equal(f.got, []string{"abc"}) {
		t.Fatalf("got %q", f.got)
	}
	if out := string(term.render()); !strings.Contains(out, "X PASTE STOPPED") {
		t.Fatalf("no status: %q", out)
	}
}

func TestRender(t *testing.T) {
	for _, size := range [][2]int{{24, 80}, {27, 132}} {
		f := newFake(size[0], size[1], 0)
		f.sc.Cells[0] = kalium5250.Cell{Rune: 'A', Color: kalium5250.ColorRed, Reverse: true, Underline: true, Blink: true}
		f.sc.Cells[1] = kalium5250.Cell{Rune: 'S', Hidden: true}
		f.sc.Cells[len(f.sc.Cells)-1].Rune = 'Z'
		f.sc.Cursor, f.sc.Lock, f.sc.Alarms = size[1]+2, kalium5250.LockProtected, 1
		out := string(New(f, uint16(size[0]+1), uint16(size[1])).render())
		for _, want := range []string{"\x1b[0;91;40;4;5;7mA", "Z", "X PROTECTED", "02/003", "\x1b[2;3H\x1b[?25h", "\a"} {
			if !strings.Contains(out, want) {
				t.Errorf("%v: missing %q", size, want)
			}
		}
		if strings.Contains(out, "S\x1b") {
			t.Errorf("%v: hidden text drawn", size)
		}
	}
}

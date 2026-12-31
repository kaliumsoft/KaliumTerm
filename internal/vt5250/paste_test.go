package vt5250

import (
	"context"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
	"golang.org/x/text/encoding/charmap"
)

// pasteSession has three fields of 3: two that send Enter when typed full, at
// rows 2 and 3, and a hidden one at row 4.
func pasteSession(t *testing.T) (*kalium5250.Session, chan []byte) {
	t.Helper()
	client, host := net.Pipe()
	t.Cleanup(func() { host.Close() })
	data := []byte{0x04, 0x40, 0x04, 0x11, 0x00, 0x08,
		0x11, 2, 1, 0x1d, 0x40, 0x80, 0x24, 0, 3, // auto enter
		0x11, 3, 1, 0x1d, 0x40, 0x80, 0x24, 0, 3,
		0x11, 4, 1, 0x1d, 0x40, 0x00, 0x27, 0, 3, // non-display
		0x04, 0x52, 0, 0}
	record := append([]byte{0, byte(10 + len(data)), 0x12, 0xa0, 0, 0, 4, 0, 0, 3}, data...)
	sent := make(chan []byte, 16)
	go func() {
		go func() {
			b := make([]byte, 512)
			for {
				n, err := host.Read(b)
				if err != nil {
					return
				}
				if n > 8 { // a record, not a negotiation
					sent <- slices.Clone(b[:n])
				}
			}
		}()
		_, _ = host.Write(append([]byte{255, 251, 0, 255, 251, 25}, append(record, 255, 239)...))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	t.Cleanup(cancel)
	s, err := kalium5250.Dial(ctx, kalium5250.Config{Conn: client})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, sent
}

func TestPasteFlows(t *testing.T) {
	row := func(s *kalium5250.Session, row int) string {
		var b strings.Builder
		for _, c := range s.Snapshot().Cells[row*80+1 : row*80+4] {
			b.WriteRune(c.Rune)
		}
		return b.String()
	}
	for _, c := range []struct {
		name, paste, first, second string
		stopped                    bool
	}{
		{"flows", "abcde", "abc", "de ", false},
		{"filled then new line", "abc\r\nde", "abc", "de ", false},
		{"filled then tab", "abc\tde", "abc", "de ", false},
		{"tab", "a\tb", "a  ", "b  ", false},
		{"left over", "abcdefghij", "abc", "def", true},
	} {
		s, sent := pasteSession(t)
		term := New(s, 25, 80)
		term.Write([]byte("\x1b[200~" + c.paste + "\x1b[201~"))
		if a, b := row(s, 1), row(s, 2); a != c.first || b != c.second {
			t.Errorf("%s: %q %q", c.name, a, b)
		}
		if got := strings.Contains(string(term.render()), "X PASTE STOPPED"); got != c.stopped {
			t.Errorf("%s: stopped %v", c.name, got)
		}
		if s.Snapshot().Lock != kalium5250.Unlocked || len(sent) != 0 {
			t.Errorf("%s: the paste sent something", c.name)
		}
	}
}

// A paste that may reach a hidden field is never recorded or played.
func TestPasteRecording(t *testing.T) {
	for paste, secret := range map[string]bool{"abc": false, "abcdefg": true} {
		s, _ := pasteSession(t)
		term := New(s, 25, 80)
		term.Record()
		term.Write([]byte("\x1b[200~" + paste + "\x1b[201~"))
		want := []Step{{Action: stepPaste, Text: paste}}
		if secret {
			want = []Step{{Action: stepPassword}}
		}
		if got := term.Recorded(); !slices.Equal(got, want) {
			t.Errorf("%s: %+v", paste, got)
		}
	}
	s, _ := pasteSession(t)
	term := New(s, 25, 80)
	if err := term.step(t.Context(), Step{Action: stepPaste, Text: "abcdefg"}); err != errPassword {
		t.Fatalf("played into a hidden field: %v", err)
	}
	if err := term.step(t.Context(), Step{Action: stepPaste, Text: "abc"}); err != nil || !(Step{Action: stepPaste, Text: "abc"}).Valid() {
		t.Fatalf("play: %v", err)
	}
}

func TestRollAndWordKeys(t *testing.T) {
	f := newFake(24, 80, 80)
	term := New(f, 25, 80)
	term.Write([]byte("\x1b[5;5~\x1b[6;5~\x1b[1;5D\x1b[1;5C"))
	if want := []string{"RollLeft", "RollRight", "PrevWord", "NextWord"}; !slices.Equal(f.got, want) {
		t.Fatalf("got %q, want %q", f.got, want)
	}
}

func TestCodeTable(t *testing.T) {
	table, err := CodeTable(37)
	if err != nil {
		t.Fatal(err)
	}
	for b := 0x40; b < 0xff; b++ { // FF is a control
		if want := charmap.CodePage037.DecodeByte(byte(b)); table[b] != want {
			t.Errorf("%02X: %q, want %q", b, table[b], want)
		}
	}
	// 273 (Germany) has Ä at 0x4A.
	if table, err = CodeTable(273); err != nil || table[0x4a] != 'Ä' || table[0xc1] != 'A' {
		t.Fatalf("273: %v", err)
	}
}

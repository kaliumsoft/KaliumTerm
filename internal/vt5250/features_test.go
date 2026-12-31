package vt5250

import (
	"context"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

func TestRenderWide(t *testing.T) {
	f := newFake(1, 6, 0)
	wide := func(i int, r rune) {
		f.sc.Cells[i] = kalium5250.Cell{Rune: r, DBCS: kalium5250.DBCSLead}
		f.sc.Cells[i+1] = kalium5250.Cell{Rune: ' ', DBCS: kalium5250.DBCSTrail}
	}
	wide(0, '日')
	f.sc.Cells[2].Rune = 'x'
	wide(3, '本')
	f.sc.Cursor = 3
	out := string(New(f, 2, 6).render())
	// The trail cell is skipped and the next cell placed by column.
	for _, want := range []string{"  \x1b[2D日\x1b[1;3Hx  \x1b[2D本\x1b[1;6H ", "\x1b[1;4H\x1b[?25h"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
	// A character that would be cut in half is not drawn.
	if out := string(New(f, 2, 4).render()); strings.Contains(out, "本") || !strings.Contains(out, "日") {
		t.Errorf("clipped: %q", out)
	}
	f.sc.Lock = kalium5250.LockDBCS
	if out := string(New(f, 2, 80).render()); !strings.Contains(out, "X WRONG WIDTH") {
		t.Errorf("no lock: %q", out)
	}
}

func TestWideInput(t *testing.T) {
	f := newFake(1, 20, 8)
	term := New(f, 2, 20)
	term.DBCS = true
	term.Write([]byte("Ａ\u3000"))
	term.Write([]byte("\x1b[200~日本\u3000語字\x1b[201~"))
	want := []string{"Ａ", "\u3000", "日本\u3000語字"}
	if !slices.Equal(f.got, want) {
		t.Fatalf("got %q, want %q", f.got, want)
	}
}

func TestChoices(t *testing.T) {
	for kind, key := range map[kalium5250.SelectionKind]string{kalium5250.SingleChoice: "/", kalium5250.MultipleChoice: " "} {
		f := newFake(24, 80, 0)
		f.sc.Selections = []kalium5250.Selection{{Kind: kind, Choices: []kalium5250.Choice{{Row: 1, Col: 4, Width: 3, Cursor: true}}}}
		term := New(f, 25, 80)
		term.Write([]byte("\x1b[<0;6;2M"))
		if want := []string{"Cursor 1,5", key}; !slices.Equal(f.got, want) {
			t.Errorf("click: got %q, want %q", f.got, want)
		}
		f.got = nil
		term.Write([]byte("\x1b[<0;20;2M")) // beside the choice
		term.Write([]byte("\x1b[200~a\x1b[201~"))
		if want := []string{"Cursor 1,19", "a"}; !slices.Equal(f.got, want) {
			t.Errorf("beside and paste: got %q, want %q", f.got, want)
		}
	}
}

// An enhanced session against a synthetic host: a window holding radio
// buttons, used with the keyboard and the mouse.
func TestEnhancedSession(t *testing.T) {
	client, host := net.Pipe()
	t.Cleanup(func() { host.Close() })
	minor := func(flags byte, text ...byte) []byte {
		return append([]byte{byte(5 + len(text)), 0x10, flags, 0, 0xe0}, text...)
	}
	field := func(typ byte, body ...byte) []byte {
		return append([]byte{0x15, 0, byte(4 + len(body)), 0xd9, typ}, body...)
	}
	radio := []byte{0x01, 0, 0, 0x11, 0, 0x01, 0, 0, 0, 3, 2, 1, 0, 0, 0, 0}
	radio = append(append(radio, minor(0, 0xc1, 0xc1)...), minor(0, 0xc2, 0xc2)...) // AA, BB
	data := []byte{0x04, 0x40, 0x04, 0x11, 0x00, 0x08, 0x11, 2, 10}
	data = append(data, field(0x51, 0x80, 0, 0, 4, 12)...) // a window
	data = append(data, 0x11, 4, 15)
	data = append(data, field(0x50, radio...)...)
	data = append(data, 0x04, 0x52, 0, 0)
	record := append([]byte{0, byte(10 + len(data)), 0x12, 0xa0, 0, 0, 4, 0, 0, 3}, data...)
	go func() {
		go func() { _, _ = io.Copy(io.Discard, host) }()
		_, _ = host.Write(append([]byte{255, 251, 0, 255, 251, 25}, append(record, 255, 239)...))
	}()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	s, err := kalium5250.Dial(ctx, kalium5250.Config{Conn: client, Enhanced: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	sc := s.Snapshot()
	if len(sc.Windows) != 1 || len(sc.Selections) != 1 || len(sc.Selections[0].Choices) != 2 {
		t.Fatalf("%+v %+v", sc.Windows, sc.Selections)
	}
	term := New(s, 25, 80)
	out := string(term.render())
	for _, want := range []string{"AA", "BB", "....", ":"} {
		if !strings.Contains(out, want) {
			t.Errorf("not drawn: %q", want)
		}
	}
	selected := func() (on []bool) {
		for _, c := range s.Snapshot().Selections[0].Choices {
			on = append(on, c.Selected)
		}
		return on
	}
	first, second := sc.Selections[0].Choices[0], sc.Selections[0].Choices[1]
	if err := s.SetCursor(first.Row, first.Col); err != nil {
		t.Fatal(err)
	}
	term.Write([]byte(" "))
	if got := selected(); !slices.Equal(got, []bool{true, false}) {
		t.Fatalf("space: %v", got)
	}
	term.Write([]byte("\x1b[3~"))
	if got := selected(); !slices.Equal(got, []bool{false, false}) {
		t.Fatalf("delete: %v", got)
	}
	click := []byte("\x1b[<0;" + strconv.Itoa(second.Col+1) + ";" + strconv.Itoa(second.Row+1) + "M")
	term.Write(click)
	term.Write(click) // a second click keeps the radio button on
	if got := selected(); !slices.Equal(got, []bool{false, true}) {
		t.Fatalf("click: %v", got)
	}
}

package vt5250

import (
	"slices"
	"strings"
	"testing"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

type viewLibrary struct {
	library
	view View
}

func (l viewLibrary) View() View { return l.view }

// put writes text on the fake's screen.
func put(f *fake, row, col int, text string) {
	for i, r := range []rune(text) {
		f.sc.Cells[row*f.sc.Cols+col+i].Rune = r
	}
}

func events(t *Terminal) *[]Event {
	var got []Event
	t.OnEvent(func(e Event) { got = append(got, e) })
	return &got
}

func TestHotspots(t *testing.T) {
	f := newFake(4, 80, 0)
	put(f, 0, 0, "See https://example.com/a. or a.b@example.org, file:///etc/passwd")
	put(f, 1, 0, "F3=Exit   F5=Refresh F12=Cancel  XF4=no F25=no")
	put(f, 2, 0, "http://hidden.example F1=Help")
	for i := range 40 {
		f.sc.Cells[2*80+i].Hidden = true
	}
	var got []string
	for _, h := range Hotspots(f.sc) {
		text := AreaText(f.sc, Area{h.Row, h.Col, h.Row, h.End - 1})
		got = append(got, strings.TrimSpace(h.URL+" "+text))
		if h.PF != 0 && !strings.HasPrefix(text, "F") {
			t.Errorf("legend %d: %q", h.PF, text)
		}
	}
	want := []string{"https://example.com/a https://example.com/a", "mailto:a.b@example.org a.b@example.org",
		"F3=Exit", "F5=Refresh", "F12=Cancel"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q", got)
	}

	term := New(f, 5, 80)
	sent := events(term)
	click := func(spec string) { term.Write([]byte("\x1b[<0;" + spec + "M\x1b[<0;" + spec + "m")) }
	click("3;2") // on F3=Exit
	click("6;1") // on the URL
	if !slices.Contains(f.got, "PF3") || len(*sent) != 1 || (*sent)[0].URL != "https://example.com/a" {
		t.Fatalf("clicks: %q %+v", f.got, *sent)
	}
	if !strings.Contains(string(term.render()), ";4mF3=Exit") {
		t.Error("hotspots are not underlined")
	}
	f.got = nil
	term.Library = viewLibrary{view: View{NoHotspots: true}}
	click("3;2")
	if slices.Contains(f.got, "PF3") {
		t.Errorf("off: %q", f.got)
	}
}

func TestDoubleClickAndWheel(t *testing.T) {
	const click, up, down = "\x1b[<0;6;2M\x1b[<0;6;2m", "\x1b[<64;6;2M", "\x1b[<65;6;2M"
	for _, off := range []bool{false, true} {
		f := newFake(24, 80, 0)
		term := New(f, 25, 80)
		term.Library = viewLibrary{view: View{NoDoubleClick: off, NoWheel: off}}
		term.Write([]byte(click + click))
		term.Write([]byte(down + down))                       // one notch
		term.Write([]byte("\x1b[<64;6;25M" + "\x1b[<2;6;2M")) // the status line, another button
		term.mouse.lastWheel = term.mouse.lastWheel.Add(-wheelPause)
		term.Write([]byte(up))
		want := []string{"Cursor 1,5", "Cursor 1,5", "Enter", "PageDown", "PageUp"}
		if off {
			want = want[:2]
		}
		if !slices.Equal(f.got, want) {
			t.Errorf("off %v: got %q, want %q", off, f.got, want)
		}
	}
}

func TestSelection(t *testing.T) {
	f := newFake(3, 20, 0)
	put(f, 0, 0, "ab 1,234.50 secret")
	put(f, 1, 0, "cd   100.00- zz")
	for i := 12; i < 18; i++ {
		f.sc.Cells[i].Hidden = true
	}
	term := New(f, 4, 20)
	term.Write([]byte("\x1b[<0;3;1M\x1b[<32;18;2M\x1b[<0;18;2m"))
	area, ok := term.Selected()
	if !ok || area != (Area{0, 2, 1, 17}) {
		t.Fatalf("area %v %v", area, ok)
	}
	text := AreaText(f.sc, area)
	if text != " 1,234.50\n   100.00- zz" {
		t.Fatalf("text %q", text)
	}
	if total, n, skipped := Sum(text, ".", ","); total != "1,134.50" || n != 2 || skipped != 1 {
		t.Fatalf("sum %q %d %d", total, n, skipped)
	}
	if !strings.Contains(string(term.render()), ";48;5;25m") {
		t.Error("the selection does not show")
	}
	term.Write([]byte("\t"))
	if _, ok := term.Selected(); ok {
		t.Error("typing keeps the selection")
	}
}

func TestSum(t *testing.T) {
	for _, c := range []struct{ text, decimal, group, want string }{
		{"1.234,5 -0,5 ,25", ",", ".", "1.234,25"},
		{"1 234.00  2 000", ".", " ", "3 234.00"},
		{"5. .5 +2", "", "", "7.5"},
		{"12/31/26 A12 1,23 --1", ".", ",", "0"},
		{"0.1 0.2 -1000000", ".", "'", "-999'999.7"},
	} {
		if got, _, _ := Sum(c.text, c.decimal, c.group); got != c.want {
			t.Errorf("%q: got %q, want %q", c.text, got, c.want)
		}
	}
}

func TestDisplayMessages(t *testing.T) {
	f := newFake(2, 40, 0)
	put(f, 1, 0, " ===>")
	for i := 46; i < 70; i++ {
		f.sc.Cells[i].Input = true
	}
	term := New(f, 3, 40)
	sent := events(term)
	f.sc.Cursor = 3
	term.Do("display-messages")
	if term.MessagesBlocked() == "" || len(f.got) != 0 || len(*sent) != 1 {
		t.Fatalf("elsewhere: %q %+v", f.got, *sent)
	}
	f.sc.Cursor = 50
	term.Do("display-messages")
	if want := []string{"Cursor 1,6", "EraseEOF", "DSPMSG", "Enter"}; !slices.Equal(f.got, want) {
		t.Fatalf("command line: %q", f.got)
	}
	f.sc.Lock = kalium5250.LockSystem
	if term.MessagesBlocked() != "The keyboard is locked" {
		t.Error("locked")
	}
}

// The app's actions reach the app, not the host, a macro or other sessions.
func TestAppActions(t *testing.T) {
	f := newFake(24, 80, 80)
	term := New(f, 25, 80)
	term.Library = viewLibrary{view: View{}}
	sent := events(term)
	term.Record()
	term.Do("copy-screen")
	if len(f.got) != 0 || len(term.Recorded()) != 0 || len(*sent) != 1 || (*sent)[0].Action != "copy-screen" {
		t.Fatalf("%q %v %+v", f.got, term.Recorded(), *sent)
	}
	term.copied = true
	term.act(Step{Action: "save-text"})
	if len(*sent) != 1 || (Step{Action: "save-text"}).Valid() || !KnownBinding("save-text") {
		t.Fatalf("%+v", *sent)
	}
}

func TestViewMarks(t *testing.T) {
	f := newFake(2, 6, 0)
	f.sc.Cells[1].Color = kalium5250.ColorYellow
	f.sc.Cursor = 3
	term := New(f, 3, 6)
	if out := string(term.render()); strings.Contains(out, "·") || strings.Contains(out, "48;5") {
		t.Fatalf("default: %q", out)
	}
	term.Library = viewLibrary{view: View{Ruler: true, Crosshair: true, Separators: true}}
	out := string(term.render())
	for _, want := range []string{"·", ";48;5;238;4m", "\x1b[2;1H\x1b[0;92;40m   \x1b[0;92;40;48;5;238m "} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in %q", want, out)
		}
	}
}

func TestClickStoppingAMacroDoesNothingElse(t *testing.T) {
	h := newHostFake()
	put(h.fake, 2, 0, "F3=Exit")
	term := New(h, 25, 80)
	term.Library = library{"m": {Name: "m", Steps: []Step{{Action: "enter"}, {Action: "tab"}}}}
	const click = "\x1b[<0;3;3M\x1b[<0;3;3m"
	term.Play("m")
	await(t, "Enter", func() bool { return h.actions() == "Enter" })
	term.Write([]byte("\x1b[<0;3;3M"))
	await(t, "the macro to stop", func() bool { return term.State().Playing == "" })
	h.lock(kalium5250.Unlocked)
	term.Write([]byte("\x1b[<0;3;3m")) // on F3=Exit
	if got := h.actions(); got != "Enter" {
		t.Fatalf("the stopping press acted: %q", got)
	}
	term.Library = viewLibrary{view: View{NoHotspots: true}}
	term.Write([]byte(click)) // the first click, not the second of a double
	if got := h.actions(); strings.Count(got, "Enter") != 1 {
		t.Fatalf("counted toward a double click: %q", got)
	}
}

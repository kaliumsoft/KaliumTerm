package native

import (
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/internal/vt5250"
)

// sentConn is a session that prints nothing and records what it is sent.
type sentConn struct {
	mu     sync.Mutex
	sent   strings.Builder
	closed chan struct{}
}

func (c *sentConn) Read([]byte) (int, error) { <-c.closed; return 0, io.EOF }
func (c *sentConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.sent.Write(p)
}
func (c *sentConn) Close() error { close(c.closed); return nil }

// take returns what term sent since the last call. Input is queued and written
// by another goroutine, so it queues a marker and waits for that to arrive.
func (c *sentConn) take(term *terminal.Terminal) string {
	const marker = "<end>"
	term.Send([]byte(marker))
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		c.mu.Lock()
		if s := c.sent.String(); strings.Contains(s, marker) || time.Now().After(deadline) {
			c.sent.Reset()
			c.mu.Unlock()
			return strings.TrimSuffix(s, marker)
		}
		c.mu.Unlock()
	}
}

func TestResetTerminal(t *testing.T) {
	if err := terminal.Load(); err != nil {
		t.Skipf("terminal library unavailable: %v", err)
	}
	// Windows ConPTY asks for mode 9001 once: a reset must leave it on.
	if strings.Contains(resetModes, "9001") {
		t.Error("the reset switches off win32-input-mode")
	}
	open := func() (*terminal.Terminal, *sentConn, *ui.Tester) {
		conn := &sentConn{closed: make(chan struct{})}
		term, err := terminal.New((terminalPrefs{}).options(conn))
		if err != nil {
			t.Fatal(err)
		}
		tt := ui.NewTester(func() { terminal.View(term).Style(terminalArea).Label("pane").Focus() }, 600, 400)
		t.Cleanup(func() { tt.Close(); _ = term.Close() })
		tt.Frame()
		return term, conn, tt
	}
	move := func(tt *ui.Tester) {
		tt.MoveTo(ui.Point{X: 100, Y: 100})
		tt.MoveTo(ui.Point{X: 200, Y: 150})
		tt.Frame()
	}
	term, conn, tt := open()
	other, otherConn, otherTT := open()
	stuck := []byte("\x1b[?1003h\x1b[?1006h\x1b[?1004h\x1b[?2004h\x1b[?1h\x1b=\x1b[=1u\x1b[?25l")
	for i := range 100 {
		term.Feed([]byte("line " + string(rune('A'+i%26)) + "\r\n"))
	}
	term.Feed([]byte("prompt$ "))
	term.Feed(stuck)
	other.Feed(stuck)
	move(tt)
	if got := conn.take(term); !strings.Contains(got, "\x1b[<") {
		t.Fatalf("mouse moves reported nothing: %q", got)
	}
	history := len(term.History())
	row, _ := term.CursorRow()

	resetTerminal(term)
	if got := conn.take(term); got != "" {
		t.Errorf("the reset sent the program %q", got)
	}
	tt.Frame()
	move(tt)
	term.Paste("a\nb")
	tt.Key(0, ui.KeyUp)
	if got := conn.take(term); got != "a\rb\x1b[A" {
		t.Errorf("after the reset, moving, pasting and Up sent %q", got)
	}
	if after, _ := term.CursorRow(); after != row || len(term.History()) != history {
		t.Errorf("cursor row %d to %d, history %d to %d bytes", row, after, history, len(term.History()))
	}
	move(otherTT)
	if got := otherConn.take(other); !strings.Contains(got, "\x1b[<") {
		t.Errorf("the other pane was reset too: %q", got)
	}

	// A killed full-screen program leaves the alternate screen too.
	term.Feed([]byte("\x1b[?1049h\x1b[5;10rfull screen\x1b[?1003h"))
	resetTerminal(term)
	if _, alt := term.CursorRow(); alt {
		t.Error("still on the alternate screen")
	}
	if after, _ := term.CursorRow(); after != row {
		t.Errorf("leaving the alternate screen moved the cursor from row %d to %d", row, after)
	}
}

// The emulator only draws 3270, 5250 and printer screens.
func TestResetItemSessions(t *testing.T) {
	for _, c := range []struct {
		input io.WriteCloser
		want  string
	}{
		{nil, "Other,Reset terminal"},
		{&vt5250.Terminal{}, "Other"},
		{&mainframeTerminal{}, "Other"},
		{printerInput{}, "Other"},
	} {
		tb := &tab{s: &session{}}
		if c.input != nil {
			tb.s.input = c.input
		}
		tt := ui.NewTester(func() {
			ui.Column().Style(s.Grow(1)).Label("pane").ContextMenu(func(m *ui.Menu) {
				m.Item("Other")
				resetItem(m, tb)
			})
		}, 200, 200)
		tt.SetSystemMenus(true)
		if err := tt.RightClick("pane"); err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(tt.Menu(), ","); got != c.want {
			t.Errorf("%T: menu %q, want %q", c.input, got, c.want)
		}
		tt.Close()
	}
}

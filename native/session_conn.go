package native

import (
	"bytes"
	"fmt"
	"io"
	"sync"
	"unicode/utf8"

	"kaliumterm/i18n"
)

// connBacklog bounds the output a sessionConn holds for a reader that does
// not keep up; older output is then dropped, as the session's buffer does.
const connBacklog = 4 << 20

var discardedNotice = i18n.K("[Earlier output was discarded]\r\n")

// sessionConn connects a terminal view to a session: Read returns the
// session's output as it arrives (after the output buffered when it was
// attached), Write types into the session, and Resize sizes its
// pseudo-terminal. Closing it detaches the view and leaves the session
// running.
//
// Latin-1 sessions are decoded to UTF-8 for display and typed text is
// encoded to Latin-1 ('?' for characters past U+00FF). Sessions that are not
// interactive (pipes, not a pseudo-terminal) are shown with bare line feeds
// as new lines, and ignore what is typed into the view: their input comes
// from the command line beside it.
type sessionConn struct {
	s           *session
	latin1      bool
	interactive bool

	mu      sync.Mutex
	cond    *sync.Cond
	pending []byte
	lastCR  bool
	eof     bool
	closed  bool

	// writeMu orders writes; partial holds the start of a UTF-8 character
	// that a write ended in, for a Latin-1 session, until the next write
	// completes it (the terminal pastes in pieces).
	writeMu sync.Mutex
	partial []byte
}

// attach returns a connection replaying the session's buffered output and
// then following it.
func (s *session) attach() *sessionConn {
	c := &sessionConn{s: s, latin1: s.info.Latin1, interactive: s.info.Interactive}
	c.cond = sync.NewCond(&c.mu)
	s.mu.Lock()
	defer s.mu.Unlock()
	output := s.output
	c.mu.Lock()
	if s.offset > 0 {
		c.pending = append(c.pending, i18n.T(discardedNotice)...)
		// The buffer then starts wherever the session dropped output.
		output = safeCut(output)
	}
	c.mu.Unlock()
	c.push(output)
	if s.closed {
		c.finish()
		return c
	}
	if s.subscribers == nil {
		s.subscribers = make(map[*sessionConn]struct{})
	}
	s.subscribers[c] = struct{}{}
	return c
}

// push queues output for the reader. The session calls it with its lock held.
func (c *sessionConn) push(data []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed || len(data) == 0 {
		return
	}
	shown := c.display(data)
	if len(c.pending)+len(shown) > connBacklog {
		all := append(c.pending, shown...)
		// Drop down to half, so the next writes append instead of copying again.
		kept := safeCut(all[len(all)-connBacklog/2:])
		c.pending = append([]byte("\r\n"+i18n.T(discardedNotice)), kept...)
	} else {
		c.pending = append(c.pending, shown...)
	}
	c.cond.Broadcast()
}

// safeCutLine is how far safeCut looks for the end of a line.
const safeCutLine = 4 << 10

// safeCut drops the start of output that was cut at an arbitrary byte,
// which can be inside a character or an escape sequence: up to the next
// line if one ends soon, else to the next character.
func safeCut(b []byte) []byte {
	if i := bytes.IndexByte(b[:min(len(b), safeCutLine)], '\n'); i >= 0 {
		return b[i+1:]
	}
	for i := 0; i < len(b) && i < utf8.UTFMax; i++ {
		if utf8.RuneStart(b[i]) {
			return b[i:]
		}
	}
	return b
}

// display converts session bytes to what the terminal shows.
func (c *sessionConn) display(data []byte) []byte {
	if !c.latin1 && c.interactive {
		return data
	}
	// append grows out for the added CRs and multibyte runes.
	out := make([]byte, 0, len(data))
	for _, b := range data {
		if !c.interactive && b == '\n' && !c.lastCR {
			out = append(out, '\r')
		}
		c.lastCR = b == '\r'
		if c.latin1 && b >= 0x80 {
			out = utf8.AppendRune(out, rune(b))
		} else {
			out = append(out, b)
		}
	}
	return out
}

// finish marks the end of the session's output: Read returns io.EOF once
// the reader has what came before.
func (c *sessionConn) finish() {
	c.mu.Lock()
	c.eof = true
	c.cond.Broadcast()
	c.mu.Unlock()
}

func (c *sessionConn) Read(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for len(c.pending) == 0 && !c.eof && !c.closed {
		c.cond.Wait()
	}
	if c.closed || len(c.pending) == 0 {
		return 0, io.EOF
	}
	n := copy(p, c.pending)
	c.pending = c.pending[n:]
	if len(c.pending) == 0 {
		c.pending = nil
	}
	return n, nil
}

// encodeInput converts typed text to the bytes the session reads.
func encodeInput(latin1 bool, text []byte) []byte {
	if !latin1 {
		return text
	}
	out := make([]byte, 0, len(text))
	for len(text) > 0 {
		r, size := utf8.DecodeRune(text)
		text = text[size:]
		if r > 0xff || (r == utf8.RuneError && size <= 1) {
			out = append(out, '?')
			continue
		}
		out = append(out, byte(r))
	}
	return out
}

func (c *sessionConn) Write(p []byte) (int, error) {
	c.mu.Lock()
	closed, ended := c.closed, c.eof
	c.mu.Unlock()
	if closed {
		return 0, io.ErrClosedPipe
	}
	if !c.interactive {
		return len(p), nil
	}
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if !ended {
		// Queued first, so that a session slow to take it delays no other.
		c.s.copyKeys(p)
	}
	text := p
	if c.latin1 {
		text = append(c.partial, p...)
		c.partial = nil
		// Keep a character the write ends inside for the next one.
		for i := len(text) - 1; i >= 0 && i > len(text)-utf8.UTFMax; i-- {
			if utf8.RuneStart(text[i]) {
				if !utf8.FullRune(text[i:]) {
					c.partial = append([]byte(nil), text[i:]...)
					text = text[:i]
				}
				break
			}
		}
	}
	if len(text) > 0 {
		if err := c.s.writeInput(encodeInput(c.latin1, text)); err != nil {
			return 0, err
		}
	}
	return len(p), nil
}

// Resize is the terminal view's size, in the order the terminal plugin
// gives it; the session's pseudo-terminal takes rows first.
func (c *sessionConn) Resize(cols, rows int) error {
	if cols <= 0 || rows <= 0 || cols > 0xffff || rows > 0xffff {
		return fmt.Errorf(i18n.T("invalid terminal size %dx%d"), cols, rows)
	}
	if !c.interactive {
		return nil
	}
	return c.s.resize(uint16(rows), uint16(cols))
}

// Close detaches the connection; the session keeps running.
func (c *sessionConn) Close() error {
	c.s.mu.Lock()
	delete(c.s.subscribers, c)
	c.s.mu.Unlock()
	c.mu.Lock()
	c.closed = true
	c.pending = nil
	c.cond.Broadcast()
	c.mu.Unlock()
	return nil
}

// handoff detaches c and returns a connection taking over its place: the
// output c has not given yet, then what follows, for a terminal made anew.
func (c *sessionConn) handoff() *sessionConn {
	next := &sessionConn{s: c.s, latin1: c.latin1, interactive: c.interactive}
	next.cond = sync.NewCond(&next.mu)
	// Lock order everywhere: writeMu, then the session's mu, then c.mu. A
	// write echoing locally holds writeMu while it takes the session's.
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.s.mu.Lock()
	defer c.s.mu.Unlock()
	c.mu.Lock()
	next.pending, next.lastCR, next.eof = c.pending, c.lastCR, c.eof
	next.partial, c.partial = c.partial, nil
	c.pending, c.closed = nil, true
	c.cond.Broadcast()
	c.mu.Unlock()
	if _, ok := c.s.subscribers[c]; ok {
		delete(c.s.subscribers, c)
		c.s.subscribers[next] = struct{}{}
	}
	return next
}

// gatedConn is the connection of a terminal made again for a tab: its reads
// wait until release, so that the old terminal's snapshot is shown before
// any later output. Writes and resizes go to the session meanwhile.
type gatedConn struct {
	mu       sync.Mutex
	target   *sessionConn
	open     chan struct{}
	once     sync.Once
	released bool
	closed   bool
}

func newGatedConn(target *sessionConn) *gatedConn {
	return &gatedConn{target: target, open: make(chan struct{})}
}

// retarget sends the gate's reads, writes and resizes to c.
func (g *gatedConn) retarget(c *sessionConn) {
	g.mu.Lock()
	g.target = c
	g.mu.Unlock()
}

// release lets reads through.
func (g *gatedConn) release() {
	g.mu.Lock()
	g.released = true
	g.mu.Unlock()
	g.once.Do(func() { close(g.open) })
}

func (g *gatedConn) current() (*sessionConn, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.target, g.closed
}

func (g *gatedConn) Read(p []byte) (int, error) {
	<-g.open
	target, closed := g.current()
	if closed && !g.isReleased() {
		return 0, io.EOF
	}
	return target.Read(p)
}

func (g *gatedConn) isReleased() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.released
}

func (g *gatedConn) Write(p []byte) (int, error) {
	target, _ := g.current()
	return target.Write(p)
}

func (g *gatedConn) Resize(cols, rows int) error {
	target, _ := g.current()
	return target.Resize(cols, rows)
}

// Close ends the gate's reads. Once released it closes its connection; a
// gate closed before then leaves the connection to its owner.
func (g *gatedConn) Close() error {
	g.mu.Lock()
	released := g.released
	g.closed = true
	target := g.target
	g.mu.Unlock()
	if released {
		return target.Close()
	}
	g.once.Do(func() { close(g.open) })
	return nil
}

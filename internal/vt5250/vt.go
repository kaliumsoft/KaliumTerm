// Package vt5250 presents a 5250 session as an xterm-compatible byte stream,
// for use as the connection behind a terminal widget.
package vt5250

import (
	"errors"
	"io"
	"sync"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

// Session is what the adapter needs from *kalium5250.Session.
type Session interface {
	Snapshot() kalium5250.Screen
	Updates() <-chan struct{}
	Done() <-chan struct{}
	Err() error
	Close() error

	Type(string) error
	Paste(string) (int, error)
	RollLeft() error
	RollRight() error
	NextWord() error
	PrevWord() error
	SetCursor(row, col int) error
	Backspace() error
	Delete() error
	EraseEOF() error
	FieldExit() error
	FieldMinus() error
	Insert() error
	Newline() error
	Tab() error
	BackTab() error
	Home() error
	Up() error
	Down() error
	Left() error
	Right() error
	Reset() error
	Enter() error
	Clear() error
	Help() error
	PageUp() error
	PageDown() error
	PF(int) error
	PA(int) error
	Dup() error
	EraseInput() error
	Print() error
	Attn() error
	SysReq() error
}

// Terminal draws a session with VT escapes (Read) and turns terminal input into
// 5250 actions (Write).
type Terminal struct {
	// DBCS says the session has a double-byte code page. Set it before use.
	DBCS bool
	// CCSID is the session's code page, 0 for 037. Set it before use.
	CCSID int
	// Library has the key bindings and macros, nil for the default keys and
	// none. Set it before use.
	Library Library

	s      Session
	redraw chan struct{}

	mu           sync.Mutex // guards the following
	rows, cols   int        // terminal size; 0 means unknown, do not clip
	prefix       bool       // the command prefix was typed
	pasteStopped bool       // a paste was cut short before filling a field
	macro        macroRun
	mouse        mouseState
	events       func(Event)

	rmu     sync.Mutex // guards the reader's state
	pending []byte
	alarms  uint64
	started bool
	eof     bool

	wmu sync.Mutex // guards the input parser
	in  []byte     // an incomplete key
	esc *time.Timer
	gen uint64 // changes on each Write, to disarm a late timer
	// copied says the input was typed in another session, which plays no
	// macro here.
	copied bool
	pasteState
}

// New adapts a connected session to a terminal of the given size.
func New(s Session, rows, cols uint16) *Terminal {
	t := &Terminal{s: s, rows: int(rows), cols: int(cols), redraw: make(chan struct{}, 1)}
	t.invalidate()
	return t
}

func (t *Terminal) invalidate() {
	select {
	case t.redraw <- struct{}{}:
	default:
	}
}

// Read returns VT output. After the session ends it returns the sequences that
// restore the terminal, then io.EOF.
func (t *Terminal) Read(p []byte) (int, error) {
	t.rmu.Lock()
	defer t.rmu.Unlock()
	for len(t.pending) == 0 {
		if t.eof {
			return 0, io.EOF
		}
		select {
		case <-t.s.Done():
			t.eof = true
			if t.started {
				t.pending = []byte(teardown)
			}
			continue
		default:
		}
		select {
		case <-t.s.Updates():
		case <-t.redraw:
		case <-t.s.Done():
			continue
		}
		t.pending = t.render()
	}
	n := copy(p, t.pending)
	t.pending = t.pending[n:]
	return n, nil
}

// Resize sets the terminal size and redraws.
func (t *Terminal) Resize(rows, cols uint16) error {
	t.mu.Lock()
	t.rows, t.cols = int(rows), int(cols)
	t.mu.Unlock()
	t.invalidate()
	return nil
}

// Close ends the session, which unblocks Read.
func (t *Terminal) Close() error {
	t.CancelPlay()
	return t.s.Close()
}

// Wait blocks until the session ends. It returns nil if it was closed by
// either side.
func (t *Terminal) Wait() error {
	<-t.s.Done()
	if err := t.s.Err(); !errors.Is(err, kalium5250.ErrClosed) && !errors.Is(err, io.EOF) {
		return err
	}
	return nil
}

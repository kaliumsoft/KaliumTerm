package vt5250

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/i18n"
)

// The steps of a macro that are not actions.
const (
	stepType     = "type"     // Text typed at the cursor
	stepPaste    = "paste"    // Text pasted, which never sends Enter
	stepCursor   = "cursor"   // the cursor moved by a click
	stepPassword = "password" // a hidden field: the user types from here
)

// Bounds of a macro.
const (
	MaxSteps = 1000
	MaxText  = 1000 // characters of one step
)

// Step is one recorded action.
type Step struct {
	Action string `json:"action"`
	Text   string `json:"text,omitempty"`
	Row    int    `json:"row,omitempty"`
	Col    int    `json:"col,omitempty"`
}

// Valid reports whether the step can be played.
func (s Step) Valid() bool {
	switch s.Action {
	case stepType, stepPaste:
		return s.Text != "" && utf8.RuneCountInString(s.Text) <= MaxText
	case stepCursor, stepPassword:
		return true
	}
	a, ok := action(s.Action)
	return ok && a.do != nil
}

// Macro is a named recording.
type Macro struct {
	Name  string `json:"name"`
	Steps []Step `json:"steps"`
}

// Library holds the user's key bindings and macros.
type Library interface {
	Binding(key string) string // an action, MacroBinding and a name, or ""
	Macro(name string) (Macro, bool)
	View() View
}

// MacroState is what a session's recorder and player are doing.
type MacroState struct {
	Recording   bool
	Sealed      bool   // the recording takes no more steps
	Playing     string // the macro's name, or ""
	Step, Total int
	Message     string // why the last recording or playback stopped
}

type macroRun struct {
	state    MacroState // guarded by Terminal.mu, as are the rest
	recorded []Step
	cancel   context.CancelFunc // of the playback
	notify   func()
}

// OnMacro has notify called, on any goroutine and without locks held, after
// State changes.
func (t *Terminal) OnMacro(notify func()) {
	t.mu.Lock()
	t.macro.notify = notify
	t.mu.Unlock()
}

// State is the recorder's and player's state.
func (t *Terminal) State() MacroState {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.macro.state
}

// change edits the macro state, then redraws and notifies.
func (t *Terminal) change(edit func(*macroRun)) {
	t.mu.Lock()
	before := t.macro.state
	edit(&t.macro)
	changed, notify := before != t.macro.state, t.macro.notify
	t.mu.Unlock()
	if changed {
		t.invalidate()
		if notify != nil {
			notify()
		}
	}
}

// Record starts a recording, unless a macro records or plays.
func (t *Terminal) Record() {
	t.change(func(m *macroRun) {
		if m.state.Recording || m.state.Playing != "" {
			return
		}
		m.recorded, m.state = nil, MacroState{Recording: true}
	})
}

// Recorded returns the steps recorded so far.
func (t *Terminal) Recorded() []Step {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]Step(nil), t.macro.recorded...)
}

// StopRecording ends a recording and drops its steps.
func (t *Terminal) StopRecording() {
	t.change(func(m *macroRun) {
		if m.state.Recording {
			m.recorded, m.state = nil, MacroState{}
		}
	})
}

// Dismiss clears the message.
func (t *Terminal) Dismiss() {
	t.change(func(m *macroRun) { m.state.Message = "" })
}

// hidden reports whether the cursor position does not display what is typed.
func hidden(sc kalium5250.Screen, at int) bool { return at < len(sc.Cells) && sc.Cells[at].Hidden }

// secretPaste reports whether pasting text may write into a hidden field: the
// cursor is in one, or the text may flow past its field on a screen with one.
func (t *Terminal) secretPaste(sc kalium5250.Screen, text string) bool {
	if hidden(sc, sc.Cursor) {
		return true
	}
	room := 0
	for i := sc.Cursor; i < len(sc.Cells) && sc.Cells[i].Input && !sc.Cells[i].Attribute; i++ {
		room++
	}
	need := utf8.RuneCountInString(text)
	if t.DBCS { // two positions, and shift characters
		need = 2*need + 2
	}
	return need > room && slices.ContainsFunc(sc.Cells, func(c kalium5250.Cell) bool { return c.Hidden })
}

// perform does the step the user asked for, and records it.
func (t *Terminal) perform(step Step) error {
	recording := t.State().Recording
	var secret bool
	var at int
	if recording && step.Action == stepType {
		sc := t.s.Snapshot()
		at, secret = sc.Cursor, hidden(sc, sc.Cursor)
	}
	if recording && step.Action == stepPaste {
		secret = t.secretPaste(t.s.Snapshot(), step.Text)
	}
	err := t.apply(&step)
	if !recording {
		return err
	}
	// The host may have redrawn between the check and the typing.
	if step.Action == stepType && !secret {
		secret = err == nil && hidden(t.s.Snapshot(), at)
	}
	switch {
	case secret:
		t.change(func(m *macroRun) {
			m.add(Step{Action: stepPassword})
			m.state.Sealed = true
			m.state.Message = i18n.T("Hidden field: it is not recorded, and the macro stops here")
		})
	case err == nil, step.Action == stepPaste && step.Text != "": // what was accepted
		t.change(func(m *macroRun) { m.add(step) })
	}
	return err
}

// add appends a step, joining typed text.
func (m *macroRun) add(step Step) {
	if !m.state.Recording || m.state.Sealed {
		return
	}
	if n := len(m.recorded); n > 0 && step.Action == stepType && m.recorded[n-1].Action == stepType &&
		utf8.RuneCountInString(m.recorded[n-1].Text+step.Text) <= MaxText {
		m.recorded[n-1].Text += step.Text
		return
	}
	if step.Action == stepPaste && utf8.RuneCountInString(step.Text) > MaxText {
		m.state.Sealed, m.state.Message = true, i18n.T("The paste is too long to record")
		return
	}
	if len(m.recorded) >= MaxSteps {
		m.state.Sealed, m.state.Message = true, i18n.T("The recording is full (%d steps)", MaxSteps)
		return
	}
	m.recorded = append(m.recorded, step)
}

// apply does the step on the session. It cuts a paste to what was accepted.
func (t *Terminal) apply(step *Step) error {
	switch step.Action {
	case stepPaste:
		n, err := t.s.Paste(step.Text)
		step.Text = string([]rune(step.Text)[:n])
		return err
	case stepType:
		for _, r := range step.Text {
			if err := t.typeRune(r); err != nil {
				return err
			}
		}
		return nil
	case stepCursor:
		return t.s.SetCursor(step.Row, step.Col)
	}
	if a, ok := action(step.Action); ok && a.do != nil {
		return a.do(t.s)
	}
	return fmt.Errorf(i18n.T("unknown action %q"), step.Action)
}

// Play starts the named macro in this session. It returns at once.
func (t *Terminal) Play(name string) { t.play(name, false) }

// PlayOnConnect plays the macro once the host has drawn a screen.
func (t *Terminal) PlayOnConnect(name string) { t.play(name, true) }

func (t *Terminal) play(name string, connect bool) {
	var macro Macro
	found := false
	if t.Library != nil {
		macro, found = t.Library.Macro(name)
	}
	ctx, cancel := context.WithCancel(context.Background())
	started := false
	t.change(func(m *macroRun) {
		switch {
		case !found:
			m.state.Message = i18n.T("Macro %q was not found", name)
		case m.state.Recording:
			m.state.Message = i18n.T("Stop recording before playing a macro")
		case m.state.Playing != "":
			m.state.Message = i18n.T("A macro is already playing")
		default:
			started = true
			m.cancel = cancel
			m.state = MacroState{Playing: macro.Name, Total: len(macro.Steps)}
		}
	})
	if !started {
		cancel()
		return
	}
	go func() {
		defer cancel()
		message := ""
		if err := t.run(ctx, macro, connect); errors.Is(err, context.Canceled) {
			message = i18n.T("Macro cancelled")
		} else if err != nil {
			message = i18n.T("Macro stopped: %s", strings.TrimPrefix(err.Error(), "kalium5250: "))
		}
		t.change(func(m *macroRun) { m.state, m.cancel = MacroState{Message: message}, nil })
	}()
}

// CancelPlay stops the playback, and reports whether one was running. No
// step runs after it returns to a caller that holds the input lock.
func (t *Terminal) CancelPlay() bool {
	t.mu.Lock()
	cancel := t.macro.cancel
	t.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	return cancel != nil
}

var errPassword = i18n.Error("type the password, then continue by hand")

// run plays macro, waiting for the host after each step.
func (t *Terminal) run(ctx context.Context, macro Macro, connect bool) error {
	ready := func(sc kalium5250.Screen) bool { return true }
	if connect {
		ready = func(sc kalium5250.Screen) bool {
			for _, c := range sc.Cells {
				if c.Input || c.Rune != ' ' && c.Rune != 0 {
					return true
				}
			}
			return false
		}
	}
	if err := t.wait(ctx, ready); err != nil {
		return err
	}
	ready = func(kalium5250.Screen) bool { return true }
	for i, step := range macro.Steps {
		t.change(func(m *macroRun) { m.state.Step = i + 1 })
		if step.Action == stepPassword {
			return errPassword
		}
		pieces := []Step{step}
		if step.Action == stepType { // a field that sends Enter is waited for
			pieces = pieces[:0]
			for _, r := range step.Text {
				pieces = append(pieces, Step{Action: stepType, Text: string(r)})
			}
		}
		for _, piece := range pieces {
			// Attention and system request work on a locked keyboard, and
			// lock nothing: wait for the host to change the screen.
			signal := piece.Action == "attn" || piece.Action == "sysreq"
			before := t.s.Snapshot()
			if err := t.step(ctx, piece); err != nil {
				return err
			}
			if signal {
				timed, stop := context.WithTimeout(ctx, signalTimeout)
				err := t.wait(timed, func(sc kalium5250.Screen) bool { return sc.Text() != before.Text() })
				stop()
				if errors.Is(err, context.DeadlineExceeded) {
					return errors.New(i18n.T("the host did not answer"))
				}
				if err != nil {
					return err
				}
			} else if err := t.wait(ctx, ready); err != nil {
				return err
			}
		}
	}
	return nil
}

var signalTimeout = 10 * time.Second

func (t *Terminal) step(ctx context.Context, step Step) error {
	t.wmu.Lock()
	defer t.wmu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if sc := t.s.Snapshot(); step.Action == stepType && hidden(sc, sc.Cursor) {
		return errPassword // never type into a hidden field
	} else if step.Action == stepPaste && t.secretPaste(sc, step.Text) {
		return errPassword
	}
	return t.apply(&step)
}

// wait returns once the keyboard is unlocked and ready accepts the screen. It
// fails on an operator error, the session's end and ctx's.
func (t *Terminal) wait(ctx context.Context, ready func(kalium5250.Screen) bool) error {
	// shortcut: polls, as the renderer consumes Updates.
	tick := time.NewTicker(20 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-t.s.Done():
			return errors.New(i18n.T("the session ended"))
		default:
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		switch sc := t.s.Snapshot(); {
		case sc.Lock == kalium5250.Unlocked:
			if ready(sc) {
				return nil
			}
		case sc.Lock != kalium5250.LockSystem:
			return fmt.Errorf(i18n.T("keyboard locked: %s"), sc.Lock)
		}
		select {
		case <-ctx.Done():
		case <-t.s.Done():
		case <-tick.C:
		}
	}
}

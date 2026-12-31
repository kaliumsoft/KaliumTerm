package native

import (
	"bytes"
	"fmt"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// keyBacklog is how many keys and pastes may wait for one session before it
// is taken to have fallen behind.
const keyBacklog = 1024

var nonInteractiveReason = i18n.K("This session has no interactive terminal")

// keyTarget writes what is typed in other terminals into one session, from a
// goroutine of its own, so that a slow session delays nothing else.
//
// shortcut: keys are encoded for the modes of the terminal they were typed in
// (cursor keys, bracketed paste, kitty keyboard), so a session in another mode
// may read some special keys differently, and the arrows a full-screen program
// gets from the mouse wheel are copied as keys; encode per target if it matters.
type keyTarget struct {
	s      *session
	latin1 bool
	ch     chan []byte
	done   chan struct{} // closed once no more is to be written
	mu     sync.Mutex    // makes push and stop one step each
	behind func()        // runs once, if the session falls behind
}

func newKeyTarget(sess *session, latin1 bool, behind func()) *keyTarget {
	q := &keyTarget{s: sess, latin1: latin1, ch: make(chan []byte, keyBacklog), done: make(chan struct{}), behind: behind}
	go q.run()
	return q
}

func (q *keyTarget) run() {
	for {
		select {
		case <-q.done:
			return
		case <-q.s.done:
			return
		case p := <-q.ch:
			if q.stopped() {
				return
			}
			// A session that takes no input is ending; the terminal typed in
			// is not concerned.
			_ = q.s.writeInputFrom(encodeInput(q.latin1, p), true)
		}
	}
}

func (q *keyTarget) stopped() bool {
	select {
	case <-q.done:
		return true
	default:
		return false
	}
}

func (q *keyTarget) stop() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if !q.stopped() {
		close(q.done)
	}
}

// push queues p without waiting. A full queue stops the target, rather than
// leaving a gap in what it is sent.
func (q *keyTarget) push(p []byte) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.stopped() {
		return
	}
	select {
	case <-q.s.done: // ended: nothing to send, and nothing fallen behind
		return
	default:
	}
	select {
	case q.ch <- p:
	default:
		close(q.done)
		go q.behind()
	}
}

// typed reports whether p, one write of a terminal, was typed or pasted by the
// user, rather than a report the terminal sends by itself: replies to queries,
// focus and mouse reports. In doubt it is not: F3 with modifiers looks like a
// cursor position report.
func typed(p []byte) bool {
	if len(p) == 0 {
		return false
	}
	if p[0] != 0x1b {
		// The later pieces of a long clipboard reply hold its terminators.
		return len(p) == 1 || !bytes.ContainsAny(p, "\x1b\x07")
	}
	rest := p[1:]
	if _, n := utf8.DecodeRune(rest); n == len(rest) { // Escape, or Alt with a key
		return true
	}
	switch rest[0] {
	case 0x1b: // Alt with a special key
		return (rest[1] == '[' || rest[1] == 'O') && typed(rest)
	case 'O':
		return len(rest) == 2
	case '[':
		if bytes.HasPrefix(p, []byte("\x1b[200~")) {
			return bytes.HasSuffix(p, []byte("\x1b[201~"))
		}
		// Arrows, editing and function keys, CSI u and win32 input. Private
		// markers, as in replies, are not parameters.
		params, final := p[2:len(p)-1], p[len(p)-1]
		return strings.IndexByte("ABCDEFHPQSZ~u_", final) >= 0 && len(bytes.Trim(params, "0123456789;:")) == 0
	}
	return false
}

// copyKeys sends what was typed in a session's terminal to the other checked
// sessions.
func (s *session) copyKeys(p []byte) {
	others := s.peers.Load()
	if others == nil || !typed(p) {
		return
	}
	p = slices.Clone(p)
	for _, q := range *others {
		q.push(p)
	}
}

// shareKeys makes the sessions send what is typed in them as the checked tabs
// say. Call it after the checks, the tabs or their sessions change.
func (g *windowGroup) shareKeys() {
	var checked []*tab
	for _, t := range g.tabs() {
		if t.receiving.Peek() && t.info.Interactive {
			checked = append(checked, t)
		}
	}
	next := make(map[*tab]*keyTarget)
	if len(checked) >= 2 {
		for _, t := range checked {
			q := g.keys[t]
			if q == nil || q.s != t.s || q.stopped() {
				q = g.newTarget(t)
			}
			next[t] = q
		}
	}
	for t, q := range g.keys {
		t.s.peers.Store(nil) // t's session now, if it was replaced
		q.s.peers.Store(nil)
		if next[t] != q {
			q.stop()
		}
	}
	g.keys = next
	for t, q := range next {
		var others []*keyTarget
		for _, other := range checked {
			if other != t {
				others = append(others, next[other])
			}
		}
		q.s.peers.Store(&others)
	}
	g.receivers.Set(len(checked))
}

func (g *windowGroup) newTarget(t *tab) *keyTarget {
	a := t.app
	// q is set before it is published to the sessions whose pushes run behind.
	var q *keyTarget
	q = newKeyTarget(t.s, t.info.Latin1, func() {
		a.update(func() {
			if g.keys[t] != q { // unchecked or closed meanwhile
				return
			}
			t.receiving.Set(false)
			g.shareKeys()
			for _, w := range g.windows {
				w.notice.Set(i18n.T("%s fell behind and no longer receives keystrokes", t.title.Peek()))
			}
		})
	})
	return q
}

// checkAll checks every session that can receive keystrokes, or none.
func (g *windowGroup) checkAll(on bool) {
	for _, t := range g.tabs() {
		t.receiving.Set(on && t.info.Interactive)
	}
	g.shareKeys()
}

func (a *nativeApp) toggleReceiving(t *tab) {
	t.receiving.Set(!t.receiving.Peek())
	a.group.shareKeys()
}

// keysStrip warns, in every window, that typing goes to several terminals.
func (a *nativeApp) keysStrip() {
	ui.Show(func() bool { return a.group.receivers.Get() >= 2 }, func() {
		ui.Row().Style(noticeStyle).Label(i18n.T("Keystrokes")).Children(func() {
			ui.Text(func() string { return i18n.T("Keystrokes go to %d terminals", a.group.receivers.Get()) }).Style(s.Grow(1), s.FontWeight(s.Semibold))
			ui.Button(i18n.T("Change…")).Style(s.TextColor(s.Palette.Text)).OnClick(func() { a.keysOpen.Set(true) })
			ui.Button(i18n.T("Stop")).Style(s.TextColor(s.Palette.Text)).OnClick(func() { a.group.checkAll(false) })
		})
	})
}

// keysDialog picks the sessions that type together.
func (a *nativeApp) keysDialog() {
	ui.Dialog(a.keysOpen, func(panel ui.Element) {
		panel.Label(i18n.T("Send keystrokes")).Style(dialogMedium)
		ui.Text(i18n.T("Send keystrokes")).Style(titleStyle)
		ui.Text(i18n.T("What you type in a checked terminal, passwords too, goes to every checked one.")).Style(mutedText)
		// The list is made again as windows, tabs or their names change.
		ui.DynamicOn(func() string {
			var key strings.Builder
			fmt.Fprintln(&key, a.group.opened.Get())
			for _, w := range a.group.windows {
				fmt.Fprintln(&key, "window")
				for _, t := range w.tabs.Get() {
					fmt.Fprintln(&key, t.id, t.title.Get())
				}
			}
			return key.String()
		}, func(string) {
			ui.ScrollView().Style(listBox).Children(func() {
				if len(a.group.tabs()) == 0 {
					ui.Text(i18n.T("No sessions")).Style(mutedText)
				}
				for _, w := range a.group.windows {
					tabs := w.tabs.Peek()
					if len(tabs) == 0 {
						continue
					}
					if len(a.group.windows) > 1 {
						heading := i18n.T("This window")
						if w != a {
							heading = i18n.T("Window: %s", w.name())
						}
						ui.Text(heading).Style(smallMuted)
					}
					for _, t := range tabs {
						ui.Row().Style(recordStyle).Children(func() {
							box := ui.Checkbox(t.receiving, t.title.Peek()).OnChange(a.group.shareKeys)
							if !t.info.Interactive {
								box.Disabled(true).Tooltip(i18n.T(nonInteractiveReason))
							}
						})
					}
				}
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("All")).OnClick(func() { a.group.checkAll(true) })
			ui.Button(i18n.T("None")).OnClick(func() { a.group.checkAll(false) })
			ui.PrimaryButton(i18n.T("Done")).OnClick(func() { a.keysOpen.Set(false) })
		})
	})
}

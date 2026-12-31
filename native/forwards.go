package native

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/internal/sshtransport/openssh"
	"kaliumterm/storage"
)

// What a forwarding rule is doing, as the Library shows it.
var (
	forwardStopped      = i18n.K("Stopped")
	forwardConnecting   = i18n.K("Connecting")
	forwardRunning      = i18n.K("Running")
	forwardReconnecting = i18n.K("Reconnecting")
	forwardEnded        = i18n.K("Ended")
	forwardFailed       = i18n.K("Failed")
)

var forwardReadyLine = regexp.MustCompile(`(?m)^` + regexp.QuoteMeta(openssh.ForwardReady) + `\r*$`)

// forwarding reports whether the session's forward is established.
func (s *session) forwarding() bool {
	select {
	case <-s.ready:
		return true
	default:
		return false // also a session that forwards nothing
	}
}

// running is the unended session of the rule, or nil. The caller holds w.mu.
func (w *workspace) running(ruleID string) *session {
	for _, s := range w.sessions {
		if s.reconnect.RuleID != ruleID {
			continue
		}
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if !closed {
			return s
		}
	}
	return nil
}

// A forward has its own tab and lifetime so SSH prompts work and other sessions can reuse it.
func (w *workspace) ensureLocalForward(ctx context.Context, id string, show func(sessionInfo)) error {
	if !slices.ContainsFunc(w.snapshot().Rules, func(r storage.Rule) bool { return r.ID == id && strings.EqualFold(r.Kind, "local") }) {
		return errors.New(i18n.T("saved local forwarding rule not found"))
	}
	w.mu.Lock()
	s := w.running(id)
	w.mu.Unlock()
	if s == nil {
		info, err := w.openSession(ctx, sessionOptions{RuleID: id}, false, nil)
		if err != nil {
			return err
		}
		s = w.lookup(info.ID)
		if show != nil {
			show(info)
		}
	}
	if s == nil {
		return errors.New(i18n.T("forward closed"))
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-s.done:
	case <-s.ready:
		select {
		case <-s.done:
		default:
			return nil
		}
	}
	_, reason, _ := w.forwardStatus(id)
	if reason == "" {
		reason = i18n.T("forward closed before it was ready")
	}
	return errors.New(reason)
}

func (a *nativeApp) showNewForward(info sessionInfo) {
	a.update(func() {
		a := a.live()
		a.connect.open.Set(false)
		a.library.open.Set(false)
		if a.registerWithSettings(info, nil) != nil {
			a.show(info.ID)
		}
	})
}

// claimForward keeps a rule from being started twice, from any window.
func (w *workspace) claimForward(ruleID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.starting[ruleID] || w.running(ruleID) != nil {
		return errors.New(i18n.T("This forwarding rule is already running"))
	}
	if w.starting == nil {
		w.starting = map[string]bool{}
	}
	w.starting[ruleID] = true
	delete(w.ended, ruleID)
	return nil
}

func (w *workspace) releaseForward(ruleID string, failed error) {
	w.mu.Lock()
	delete(w.starting, ruleID)
	w.mu.Unlock()
	if failed != nil {
		w.setForwardEnded(ruleID, failed.Error())
	}
}

func (w *workspace) setForwardEnded(ruleID, reason string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ended == nil {
		w.ended = map[string]string{}
	}
	w.ended[ruleID] = reason
}

func (w *workspace) forgetForward(ruleID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.ended, ruleID)
}

// forwardStatus is the rule's state, why it failed, and its running session.
func (w *workspace) forwardStatus(ruleID string) (state, reason, sessionID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if s := w.running(ruleID); s != nil {
		if s.forwarding() {
			return forwardRunning, "", s.info.ID
		}
		return forwardConnecting, "", s.info.ID
	}
	if w.starting[ruleID] {
		return forwardConnecting, "", ""
	}
	reason, ok := w.ended[ruleID]
	switch {
	case !ok:
		return forwardStopped, "", ""
	case reason == "":
		return forwardEnded, "", ""
	}
	return forwardFailed, reason, ""
}

// forwardFailure says why a forwarding session ended: ssh's own last lines,
// as its exit status says nothing.
func forwardFailure(options sessionOptions, err error, output []byte) string {
	if err == nil {
		return ""
	}
	if options.nativeSSH != nil {
		return err.Error()
	}
	output = escapes.ReplaceAll(output[max(0, len(output)-loginLimit):], nil)
	lines := strings.FieldsFunc(string(output), func(r rune) bool { return r == '\r' || r == '\n' })
	lines = slices.DeleteFunc(lines, func(line string) bool {
		return strings.TrimSpace(line) == "" || line == openssh.ForwardReady
	})
	return strings.Join(append(lines[max(0, len(lines)-3):], err.Error()), "\n")
}

// ruleRoute reads a forwarding rule as a route: who listens, where it leads
// and through which host.
func ruleRoute(data storage.Data, id string) string {
	i := slices.IndexFunc(data.Rules, func(r storage.Rule) bool { return r.ID == id })
	if i < 0 {
		return ""
	}
	rule := data.Rules[i]
	host := i18n.T("unknown host")
	if j := slices.IndexFunc(data.Hosts, func(h storage.Host) bool { return h.ID == rule.HostID }); j >= 0 {
		host = data.Hosts[j].Title()
	}
	f, err := forwardRule(rule)
	if err != nil {
		return i18n.T("%s · %s · via %s", i18n.T(string(rule.Kind)), err.Error(), host)
	}
	var route string
	switch f.Kind {
	case "dynamic":
		route = i18n.T("Dynamic · SOCKS5 on %s", f.Bind)
	case "remote":
		route = i18n.T("Remote · server listens on %s → %s from this computer", f.Bind, f.Destination)
	default:
		route = i18n.T("Local · %s → %s", f.Bind, f.Destination)
	}
	return i18n.T("%s · via %s", route, host)
}

type forwardState struct {
	label, reason string
	active        bool // Stop and Show take the place of Start
	tab           *tab // the tab of an active forward, in any window
}

// forwardsChanged has the Library of every window show the rules anew.
func (a *nativeApp) forwardsChanged() {
	a.group.forwards.Update(func(n int) int { return n + 1 })
}

func (a *nativeApp) forwardState(ruleID string) forwardState {
	label, reason, sessionID := a.w.forwardStatus(ruleID)
	state := forwardState{label: label, reason: reason, active: label == forwardRunning || label == forwardConnecting}
	for _, t := range a.group.tabs() {
		switch {
		case t.s.reconnect.RuleID != ruleID:
		case sessionID != "" && t.info.ID == sessionID:
			state.tab = t
		case !state.active && t.retrying.Peek():
			state.label, state.active, state.tab = forwardReconnecting, true, t
		}
	}
	return state
}

func (a *nativeApp) forwardStatusText(ruleID string) {
	state := a.forwardState(ruleID)
	color := s.TextColor(s.Palette.TextMuted)
	switch state.label {
	case forwardRunning:
		color = s.TextColor(s.Palette.Success)
	case forwardFailed:
		color = errorText
	}
	text := ui.Text(i18n.T(state.label)).Style(smallMuted, color)
	if state.reason != "" {
		text.Tooltip(state.reason)
	}
}

// showForward shows the tab of an active forward, in its window.
func (a *nativeApp) showForward(ruleID string) {
	t := a.forwardState(ruleID).tab
	if t == nil {
		return
	}
	owner := t.app
	a.library.open.Set(false)
	owner.library.open.Set(false)
	if owner != a && owner.win != nil {
		owner.win.Focus()
	}
	owner.pick(t.id)
}

// stopForward closes the forward's tab, asking as closing it does.
func (a *nativeApp) stopForward(ruleID string) {
	t := a.forwardState(ruleID).tab
	if t == nil {
		return
	}
	owner := t.app
	if owner != a && owner.win != nil && t.needsConfirm() {
		owner.win.Focus() // the question shows there
	}
	owner.requestClose(t)
}

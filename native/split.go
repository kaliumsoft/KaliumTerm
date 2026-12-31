package native

import (
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// splitRequest is a split waiting for its second session: the session it
// goes beside, and "horizontal" (side by side) or "vertical".
type splitRequest struct {
	beside, orientation string
}

// splitActive splits the active session's pane. It asks what goes beside
// it: another open session, a new local shell or a new connection. A pane
// already in a group asks nothing: the group is arranged that way.
func (a *nativeApp) splitActive(orientation string) {
	if t := a.target(); t == nil {
		// Nothing to split; one session will show alone.
		a.splitReq = nil
	} else if tree := a.tree(t.id); tree != nil {
		a.splitReq = nil
		a.arrange(tree, orientation == "vertical")
		return
	} else {
		a.splitReq = &splitRequest{beside: t.id, orientation: orientation}
	}
	a.splitOpen.Set(true)
}

// splitCandidates are the open sessions that can go beside the one being
// split.
func (a *nativeApp) splitCandidates() []*tab {
	var out []*tab
	for _, t := range a.tabs.Get() {
		if a.splitReq != nil && t.id == a.splitReq.beside {
			continue
		}
		out = append(out, t)
	}
	return out
}

// placeSplit shows the session id beside the one the pending split was
// asked for, or alone without one, and ends the request.
func (a *nativeApp) placeSplit(id string) {
	req := a.splitReq
	a.splitReq = nil
	if req == nil {
		a.show(id)
		return
	}
	a.placeBeside(req.beside, id, req.orientation == "vertical", false)
}

// placeNew shows a session just opened: in the pending split if a split
// asked for a new connection, else alone.
func (a *nativeApp) placeNew(id string) {
	if a.splitReq != nil && a.splitConnecting {
		a.splitConnecting = false
		a.placeSplit(id)
		return
	}
	a.show(id)
}

// splitDialog asks what to show beside the split session.
func (a *nativeApp) splitDialog() {
	// A split abandoned by closing the dialog, or the connect dialog it
	// opened, is forgotten.
	ui.Watch(a.splitOpen.Get, func(open, was bool) {
		if was && !open && !a.splitConnecting {
			a.splitReq = nil
		}
	})
	ui.Watch(a.connect.open.Get, func(open, was bool) {
		if was && !open && a.splitConnecting {
			a.splitConnecting = false
			a.splitReq = nil
		}
	})
	ui.Dialog(a.splitOpen, func(panel ui.Element) {
		panel.Label(i18n.T("Split pane")).Style(dialogMedium)
		ui.Text(i18n.T("Split pane")).Style(titleStyle)
		ui.Text(i18n.T("Choose the session to show in the new pane.")).Style(mutedText)
		ui.Show(func() bool { return len(a.splitCandidates()) > 0 }, func() {
			ui.Text(i18n.T("Open sessions")).Style(smallMuted)
			ui.Column().Style(splitList).Children(func() {
				ui.For(a.splitCandidates, func(t *tab) string { return t.id }, func(t *tab) {
					ui.ButtonBase().Label(func() string { return i18n.T("Use %s", t.title.Get()) }).Style(splitChoice).OnClick(func() {
						a.splitOpen.Set(false)
						a.placeSplit(t.id)
					}).Children(func() {
						ui.Text(t.title).Style(s.Grow(1), s.MinWidth(0), s.MaxLines(1))
						ui.Text(func() string { return i18n.T(t.sessionState()) }).Style(smallMuted)
					})
				})
			})
		})
		ui.Text(i18n.T("New session")).Style(smallMuted)
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Button(i18n.T("New local shell")).OnClick(func() {
				a.splitConnecting = true // kept through the dialog closing
				a.splitOpen.Set(false)
				a.start(sessionOptions{}, func(info sessionInfo, err error) {
					a.splitConnecting = false
					if err != nil {
						a.splitReq = nil
						a.report(err)
						return
					}
					a.placeSplit(info.ID)
				})
			})
			ui.Button(i18n.T("New connection…")).OnClick(func() {
				a.splitConnecting = true
				a.splitOpen.Set(false)
				a.openConnect()
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { a.splitOpen.Set(false) })
		})
	})
}

var (
	splitList   = s.Of(s.Gap(4), s.MaxHeight(260), s.Overflow(s.Scroll))
	splitChoice = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(8, 10), s.Radius(8),
		s.Background(s.Palette.Surface), s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer),
		s.Hover(s.Background(s.Palette.SurfaceHover)), s.Focused(s.Background(s.Palette.SurfaceHover)))
)

package native

import (
	"image"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// windowGroup is what the program's windows share. Each is a nativeApp with
// tabs of its own. Only the main thread uses it.
type windowGroup struct {
	windows []*nativeApp
	focused *nativeApp // the window last used, which the menu acts on
	files   []*filesWindow
	quitOK  bool // the user confirmed quitting with sessions running
	// keys are the checked sessions typing together, receivers how many are
	// checked, and opened counts windows opened, which lists of all tabs watch.
	keys      map[*tab]*keyTarget
	receivers *ui.Signal[int]
	forwards  *ui.Signal[int] // counts changes to what forwarding rules run
	opened    *ui.Signal[int]
	// settingsSaved is the last settings save; the next waits for it, so saves land in order.
	settingsSaved chan struct{}
	// unsaved are the download folders of closed tabs not yet answered, and
	// folderUses counts the downloads to a tab's folder, to tell the last.
	unsaved    []*folderOffer
	folderUses int
}

// tabs are those of every window.
func (g *windowGroup) tabs() []*tab {
	var out []*tab
	for _, a := range g.windows {
		out = append(out, a.tabs.Get()...)
	}
	return out
}

// live is a, or another window once a has closed.
func (a *nativeApp) live() *nativeApp {
	if slices.Contains(a.group.windows, a) || len(a.group.windows) == 0 {
		return a
	}
	return a.group.windows[0]
}

// openWindow opens another window of the program, at a place on the screen
// if one is given.
func (a *nativeApp) openWindow(at *mygo.Point) *nativeApp {
	b := newNativeApp(a.w, a.loadErr)
	b.group, b.data, b.home, b.prefs = a.group, a.data, a.home, a.prefs
	b.scanKeys, b.resolveSSHTargets = a.scanKeys, a.resolveSSHTargets
	b.ctx.Store(a.ctx.Load())
	b.group.windows = append(b.group.windows, b)
	b.group.opened.Update(func(n int) int { return n + 1 })
	if a.win != nil { // else no native app, as in tests: the caller shows b.view
		b.openNative(at)
	}
	return b
}

func (a *nativeApp) openNative(at *mygo.Point) {
	if at != nil { // keep the menu and tabs on the screen
		area := mygo.Screen.DisplayNearestPoint(*at).WorkArea
		at = &mygo.Point{X: max(area.X, at.X), Y: max(area.Y, at.Y)}
	}
	a.win = mygo.NewWindow(framed(mygo.WindowOptions{
		Title: "KaliumTerm", Width: 1180, Height: 760, MinWidth: 640, MinHeight: 420, Position: at,
		Content: ui.View(a.view),
	}))
	a.frame.track(a.win)
	a.win.OnFocus(func() { a.group.focused = a })
	a.win.OnClose(func(e *mygo.CloseEvent) {
		if a.closeBlocked() {
			e.PreventDefault()
		}
	})
	a.win.OnClosed(func() { a.update(a.closed) })
}

// closeBlocked asks before closing the window while its sessions run, and
// before quitting when it is the last one.
func (a *nativeApp) closeBlocked() bool {
	if len(a.group.windows) < 2 {
		return a.quitBlocked(false)
	}
	if a.group.quitOK || a.closeOK {
		return false
	}
	offers := a.folderOffers(a.tabs.Peek(), a.group.unsaved...)
	running := slices.ContainsFunc(a.tabs.Peek(), (*tab).needsConfirm)
	if !running && !a.downloading() && len(offers) == 0 {
		return false
	}
	ask := &confirmRequest{title: i18n.T("Close this window?"), ok: i18n.T("Close window"), destructive: running}
	if running {
		ask.message = i18n.T("Sessions are still running. Closing the window ends them.")
	}
	if a.downloading() {
		ask.message = i18n.T("Files are downloading. Closing this window stops them and ends its sessions.")
		ask.destructive = true
	}
	save := a.folderCheck(ask, offers)
	ask.onOK = func() {
		if !save() {
			return
		}
		if len(a.group.windows) < 2 && a.quitBlocked(false) { // the others closed meanwhile: this quits
			return
		}
		a.closeOK = true
		a.closeWindow()
	}
	a.ask(ask)
	return true
}

func (t *tab) needsConfirm() bool { return !t.closed.Peek() && !t.skipConfirm }

func (a *nativeApp) closeWindow() {
	if a.win != nil {
		a.win.Destroy()
		return
	}
	a.closed()
}

// closed ends the sessions of a closed window, and hands its SFTP windows to
// another. Closing the last window leaves that to the quit.
func (a *nativeApp) closed() {
	for _, d := range a.downloads.Peek() {
		d.cancel()
	}
	g := a.group
	if len(g.windows) < 2 || !slices.Contains(g.windows, a) {
		return
	}
	g.windows = slices.DeleteFunc(g.windows, func(b *nativeApp) bool { return b == a })
	if g.focused == a {
		g.focused = g.windows[0]
	}
	for _, t := range slices.Clone(a.tabs.Peek()) {
		a.closeTab(t)
	}
	a.closeSettings()
	for _, v := range g.files {
		if v.a == a {
			v.a = g.windows[0]
		}
	}
}

// removeTab takes t out of the window, and leaves its session alone.
func (a *nativeApp) removeTab(t *tab) {
	if a.renaming.Peek() == t {
		a.renaming.Set(nil)
	}
	if a.closing.Peek() == t {
		a.closing.Set(nil)
	}
	if a.settings.target.Peek() == t {
		a.closeSettings()
		a.settings.target.Set(nil)
	}
	tree := a.tree(t.id)
	a.ungroup(t.id)
	a.forwardsChanged()
	tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()), func(other *tab) bool { return other == t })
	a.tabs.Set(tabs)
	if a.focused.Peek() == t.id {
		a.focused.Set("")
	}
	if a.active.Peek() == t.id {
		next := ""
		if tree != nil {
			next = tree.without(t.id).firstID()
		} else if len(tabs) > 0 {
			next = tabs[0].id
		}
		a.active.Set(next)
	}
}

// moveTab moves t to the window to, in the place of the tab at, or to the end
// without one. A window left without tabs closes. In its own window, a tab
// dropped on one of its group swaps their panes; dropped on another tab, it
// leaves its group. No group is split by a tab dropped on it: the tab goes
// before it, or after it.
//
// A terminal shows in one view at a time, and a view going away clears the
// rows it showed: the old window lets go of it before the new one shows it.
func (a *nativeApp) moveTab(t *tab, to *nativeApp, at *tab) {
	a.moveTabThen(t, to, at, false, func() { to.show(t.id) })
}

// moveTabThen is moveTab, after a group of at if after, and with show showing
// t in another window.
func (a *nativeApp) moveTabThen(t *tab, to *nativeApp, at *tab, after bool, show func()) {
	if a.tab(t.id) != t || t == at || !slices.Contains(to.group.windows, to) {
		return
	}
	if at != nil && to.tab(at.id) != at {
		at = nil
	}
	if to == a {
		if at != nil {
			a.reorder(t, at, after)
		}
		return
	}
	place := -1
	if at != nil {
		block := to.block(at)
		place = slices.Index(to.tabs.Peek(), block[0])
		if after && len(block) > 1 {
			place += len(block)
		}
	}
	a.removeTab(t)
	t.app = to
	to.watchMacro(t)
	if place < 0 {
		place = len(to.tabs.Peek())
	}
	to.tabs.Set(slices.Insert(slices.Clone(to.tabs.Peek()), place, t))
	a.update(func() {
		if to.tab(t.id) == t {
			show()
			if to.win != nil {
				to.win.Focus()
			}
		}
		if len(a.tabs.Peek()) == 0 {
			a.closeWindow()
		}
	})
}

// takeOut takes the pane of t out of its group, for t to show alone. A group
// on screen stays, with the keyboard in one of the panes left.
func (a *nativeApp) takeOut(t *tab) {
	tree := a.tree(t.id)
	if tree == nil {
		return
	}
	showing, keyboard := a.visible(t.id), a.keyboardID()
	a.ungroup(t.id)
	if showing {
		if keyboard == t.id {
			keyboard = tree.without(t.id).firstID()
		}
		a.show(keyboard)
	}
}

// reorder moves t to the place of the tab at.
func (a *nativeApp) reorder(t, at *tab, after bool) {
	tree := a.tree(t.id)
	if tree != nil && tree.has(at.id) {
		a.swapPanes(t.id, at.id)
		return
	}
	a.takeOut(t)
	target, tabs := a.block(at), a.tabs.Peek()
	if tree == nil && len(target) == 1 { // t takes the place of at
		after = slices.Index(tabs, t) < slices.Index(tabs, at)
	}
	tabs = slices.DeleteFunc(slices.Clone(tabs), func(other *tab) bool { return other == t })
	place := slices.Index(tabs, target[0])
	if after {
		place += len(target)
	}
	a.tabs.Set(slices.Insert(tabs, place, t))
}

// leaveGroup takes t out of its group, to the start of the title bar or its
// end. A tab that shows alone stays.
func (a *nativeApp) leaveGroup(t *tab, start bool) {
	if a.tree(t.id) == nil {
		return
	}
	a.takeOut(t)
	tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()), func(other *tab) bool { return other == t })
	place := len(tabs)
	if start {
		place = 0
	}
	a.tabs.Set(slices.Insert(tabs, place, t))
}

// detachTab moves t to a window of its own. The only tab of a window has one already.
func (a *nativeApp) detachTab(t *tab, at *mygo.Point) {
	if a.tab(t.id) == t && len(a.tabs.Peek()) > 1 {
		a.moveTab(t, a.openWindow(at), nil)
	}
}

// name tells the window from the others in a menu, by the tab it shows.
func (a *nativeApp) name() string {
	if t := a.tab(a.active.Peek()); t != nil {
		return t.title.Peek()
	}
	return i18n.T("Empty window")
}

// tabFormat marks a dragged tab. Other programs take nothing from it.
const tabFormat transfer.Format = "application/x-kaliumterm-tab"

// draggedTab is a tab being dragged, and where it was dropped. It moves once
// the drag is over, as its element and window must last until then.
type draggedTab struct {
	t  *tab
	to *nativeApp
	at *tab
	// after says it was dropped nearer the end of the group of at.
	after bool
	// strip says it was dropped on the empty part of the title bar, atStart
	// before the tabs.
	strip, atStart bool
	// beside is the tab whose pane it was dropped on, at the side vertical
	// and before say (dropSide), or in its place if swap.
	beside                 string
	vertical, before, swap bool
}

func (d *draggedTab) finish(result transfer.Result) {
	from := d.t.app
	switch {
	case d.beside != "":
		if d.beside == d.t.id { // its own pane
			return
		}
		if d.swap { // a tab of its group, so of the same window
			d.to.swapPanes(d.t.id, d.beside)
			return
		}
		place := func() { d.to.placeBeside(d.beside, d.t.id, d.vertical, d.before) }
		if d.to != from {
			from.moveTabThen(d.t, d.to, nil, false, place)
		} else if from.tab(d.t.id) == d.t {
			place()
		}
	case d.strip && d.to == from:
		if from.tab(d.t.id) == d.t {
			from.leaveGroup(d.t, d.atStart)
		}
	case d.to != nil:
		from.moveTabThen(d.t, d.to, d.at, d.after, func() { d.to.show(d.t.id) })
	case result.Canceled && !result.Escaped && result.Err == nil:
		from.detachTab(d.t, windowPlace(result.Point))
	}
}

// windowPlace puts a new window's tab strip under the pointer.
func windowPlace(p image.Point) *mygo.Point {
	if p == (image.Point{}) { // unknown, as on Wayland
		return nil
	}
	return &mygo.Point{X: p.X - 260, Y: p.Y - 20}
}

// dragTab makes el, the button of t, drag the tab.
func dragTab(el ui.Element, t *tab) {
	var d *draggedTab
	el.DragFrom(func() any { d = &draggedTab{t: t}; return d }).
		DragData(transfer.New(transfer.NewItem(transfer.Bytes(tabFormat, []byte("tab")))), transfer.DragOptions{Done: func(r transfer.Result) {
			if d != nil {
				d.finish(r)
			}
		}})
}

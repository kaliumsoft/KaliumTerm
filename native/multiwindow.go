package native

import (
	"image"
	"slices"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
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
	opened    *ui.Signal[int]
	// settingsSaved is the last settings save; the next waits for it, so saves land in order.
	settingsSaved chan struct{}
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
	if a.group.quitOK || a.closeOK || !slices.ContainsFunc(a.tabs.Peek(), (*tab).needsConfirm) {
		return false
	}
	a.ask(&confirmRequest{title: "Close this window?", message: "Sessions are still running. Closing the window ends them.", ok: "Close window", destructive: true,
		onOK: func() {
			if len(a.group.windows) < 2 && a.quitBlocked(false) { // the others closed meanwhile: this quits
				return
			}
			a.closeOK = true
			a.closeWindow()
		}})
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
	tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()), func(other *tab) bool { return other == t })
	a.tabs.Set(tabs)
	if a.focused == t.id {
		a.focused = ""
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
// without one. A window left without tabs closes.
//
// A terminal shows in one view at a time, and a view going away clears the
// rows it showed: the old window lets go of it before the new one shows it.
func (a *nativeApp) moveTab(t *tab, to *nativeApp, at *tab) {
	a.moveTabThen(t, to, at, func() { to.show(t.id) })
}

// moveTabThen is moveTab, with show showing t in another window.
func (a *nativeApp) moveTabThen(t *tab, to *nativeApp, at *tab, show func()) {
	if a.tab(t.id) != t || t == at || !slices.Contains(to.group.windows, to) {
		return
	}
	place := slices.Index(to.tabs.Peek(), at)
	if to == a {
		if place >= 0 {
			tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()), func(other *tab) bool { return other == t })
			a.tabs.Set(slices.Insert(tabs, place, t))
		}
		return
	}
	a.removeTab(t)
	t.app = to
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
	return "Empty window"
}

// tabFormat marks a dragged tab. Other programs take nothing from it.
const tabFormat transfer.Format = "application/x-kaliumterm-tab"

// draggedTab is a tab being dragged, and where it was dropped. It moves once
// the drag is over, as its element and window must last until then.
type draggedTab struct {
	t  *tab
	to *nativeApp
	at *tab
	// beside is the tab whose pane it was dropped on, at the side vertical
	// and before say (dropSide).
	beside           string
	vertical, before bool
}

func (d *draggedTab) finish(result transfer.Result) {
	from := d.t.app
	switch {
	case d.beside != "":
		if d.beside == d.t.id { // its own pane
			return
		}
		place := func() { d.to.placeBeside(d.beside, d.t.id, d.vertical, d.before) }
		if d.to != from {
			from.moveTabThen(d.t, d.to, nil, place)
		} else if from.tab(d.t.id) == d.t {
			place()
		}
	case d.to != nil:
		from.moveTab(d.t, d.to, d.at)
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

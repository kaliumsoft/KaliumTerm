package native

import (
	"slices"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// The tab strip scrolls without a scroll bar. An arrow at either end shows
// that tabs are hidden that way: a click on it scrolls, and holding it
// lists them.

const (
	tabHold  = 400 * time.Millisecond // a press on an arrow this long lists
	tabSlack = 1                      // DIPs of rounding that hide no tab
)

type tabSide int

const (
	tabsLeft tabSide = iota
	tabsRight
)

type tabStrip struct {
	scroll *ui.ScrollState
	size   ui.Reader[ui.Size] // of the tab bar, arrows and + button included
	menu   [2]*ui.Signal[bool]
}

func newTabStrip() tabStrip {
	return tabStrip{scroll: ui.NewScrollState(), menu: [2]*ui.Signal[bool]{ui.NewSignal(false), ui.NewSignal(false)}}
}

// tabBar is the strip of tabs, its arrows and the + button after it.
func (a *nativeApp) tabBar() {
	bar := ui.Row().Style(tabBarStyle)
	a.strip.size = bar.Size()
	bar.OnDrop(func(d *draggedTab, p ui.Point) {
		_, overflow := a.tabView()
		d.to, d.strip, d.atStart = a, true, overflow && p.X < bar.Bounds().X+tabArrowWidth
	})
	bar.OnScroll(a.wheelTabs).Children(func() {
		a.tabArrow(tabsLeft)
		ui.Row().Style(tabStripStyle).Label(i18n.T("Sessions")).Role(ui.RoleTabList).TrackScroll(a.strip.scroll).Scrollbars(false).Children(func() {
			ui.For(a.tabs.Get, func(t *tab) string { return t.id }, a.tabButton)
		})
		a.tabArrow(tabsRight)
		ui.ButtonBase().Label(i18n.T("New connection")).Tooltip(i18n.T("Open Library")).Style(iconButton, s.MarginLeft(newTabMargin)).
			OnClick(func() { a.library.collection.Set("Hosts"); a.library.filter.Set(""); a.openLibrary() }).Children(func() { ui.Text("+").Style(iconGlyph) })
	})

	type shown struct {
		id       string
		at       int // moves as tabs are reordered
		overflow bool
		width    float32
	}
	ui.Watch(func() shown {
		id := a.keyboardID()
		_, overflow := a.tabView()
		return shown{id, slices.IndexFunc(a.tabs.Get(), func(t *tab) bool { return t.id == id }), overflow, a.strip.size.Get().Width}
	}, func(now, _ shown) { a.revealTab(now.id) })
}

// tabsWidth is how wide n tabs are when they overflow, side by side: a scrolling
// strip does not shrink them.
func tabsWidth(n int) float32 { return float32(max(n*(tabWidth+tabGap)-tabGap, 0)) }

// tabView returns how wide the strip is between its arrows, and whether the
// tabs overflow the room it has without them. Neither depends on whether the
// arrows show, so showing them cannot undo the reason for it.
func (a *nativeApp) tabView() (view float32, overflow bool) {
	room := a.strip.size.Get().Width - (iconButtonSize + newTabMargin + tabGap)
	return room - 2*(tabArrowWidth+tabGap), room > 0 && tabsWidth(len(a.tabs.Get())) > room+tabSlack
}

// hiddenTabs are the tabs wholly or partly out of view on side, in order.
func (a *nativeApp) hiddenTabs(side tabSide) (hidden []*tab) {
	view, overflow := a.tabView()
	if !overflow {
		return nil
	}
	x := a.strip.scroll.X()
	for i, t := range a.tabs.Get() {
		start := float32(i * (tabWidth + tabGap))
		if side == tabsLeft && start < x-tabSlack || side == tabsRight && start+tabWidth > x+view+tabSlack {
			hidden = append(hidden, t)
		}
	}
	return hidden
}

// tabsAt is where the strip is, or is on its way to.
func (a *nativeApp) tabsAt() float32 {
	if x, _, ok := a.strip.scroll.Target(); ok {
		return x
	}
	return a.strip.scroll.X()
}

// scrollTabs scrolls the strip to x, within its ends.
func (a *nativeApp) scrollTabs(x float32, animation ...ui.Animation) {
	view, _ := a.tabView()
	a.strip.scroll.ScrollTo(max(0, min(x, tabsWidth(len(a.tabs.Peek()))-view)), 0, animation...)
}

// revealTab scrolls as little as shows the tab id whole.
func (a *nativeApp) revealTab(id string) {
	view, overflow := a.tabView()
	i := slices.IndexFunc(a.tabs.Peek(), func(t *tab) bool { return t.id == id })
	if !overflow || i < 0 {
		return
	}
	start := float32(i * (tabWidth + tabGap))
	at := a.tabsAt()
	x := min(at, tabsWidth(len(a.tabs.Peek()))-view)
	if x = min(max(x, start+tabWidth-view), start); x != at {
		a.scrollTabs(x)
	}
}

// pageTabs scrolls by a view less a tab, at least by a tab.
func (a *nativeApp) pageTabs(side tabSide) {
	view, _ := a.tabView()
	step := max(view-(tabWidth+tabGap), tabWidth+tabGap)
	if side == tabsLeft {
		step = -step
	}
	a.scrollTabs(a.tabsAt()+step, ui.Smooth)
}

// wheelTabs scrolls the strip sideways, by an upright wheel too.
func (a *nativeApp) wheelTabs(ev ui.ScrollEvent) bool {
	if _, overflow := a.tabView(); !overflow {
		return false
	}
	d := ev.DY
	if max(ev.DX, -ev.DX) > max(ev.DY, -ev.DY) {
		d = ev.DX
	}
	if ev.Precise { // a touchpad follows the fingers
		a.scrollTabs(a.tabsAt() + d)
	} else {
		a.scrollTabs(a.tabsAt()+d, ui.Smooth)
	}
	return true
}

func (a *nativeApp) tabArrow(side tabSide) {
	label, glyph, align := i18n.T("More tabs to the left"), "‹", s.Start
	if side == tabsRight {
		label, glyph, align = i18n.T("More tabs to the right"), "›", s.End
	}
	c := ui.Current()
	shown := func() bool { return len(a.hiddenTabs(side)) > 0 }
	list := func(m *ui.Menu) {
		m.MaxWidth(320)
		for _, t := range a.hiddenTabs(side) {
			m.Item(t.title.Get()).ID(t.id).OnClick(func() {
				if a.tab(t.id) == t { // not closed or moved since
					a.pick(t.id)
				}
			})
		}
	}
	var cancel func() // the hold under way
	held := false     // the press listed the tabs, so its release must not scroll
	stop := func() {
		if cancel != nil {
			cancel()
			cancel = nil
		}
	}
	// The place takes the presses while its arrow does not show, which would
	// otherwise drag the window, or double-click the title bar.
	ui.Column().Style(tabArrowSlot).OnPointer(func(ui.PointerEvent) {}).Hidden(func() bool {
		_, overflow := a.tabView()
		return !overflow
	}).Children(func() {
		ui.ButtonBase().Label(label).Tooltip(i18n.T("%s. Hold to list them", label)).KeepFocus().
			Style(iconButton, tabArrowButton, s.When(func() bool { return !shown() }, s.Invisible(true))).
			OnPress(func(down bool) {
				stop()
				if down {
					held = false
					cancel = c.After(tabHold, func() {
						if shown() {
							held = true
							a.strip.menu[side].Set(true)
						}
					})
				}
			}).
			OnPointer(func(ev ui.PointerEvent) {
				if ev.Kind == ui.PointerMove && (ev.X < 0 || ev.Y < 0 || ev.X >= tabArrowWidth || ev.Y >= iconButtonSize) {
					stop() // dragged off
				}
			}).
			OnClick(func() {
				if held {
					held = false
					return
				}
				a.pageTabs(side)
			}).
			OnKey(func(k ui.KeyEvent) bool {
				held = false // a key's click is no hold's release
				if k.Mods != 0 || k.Key != ui.KeyDown {
					return false
				}
				a.strip.menu[side].Set(true)
				return true
			}).
			PopoverMenu(list). // right click and the menu key
			Children(func() { ui.Text(glyph).Style(iconGlyph) })
		// The menu a hold opens hangs from here: on the arrow itself, a
		// click would open it.
		ui.Box().Style(tabMenuAnchor).PopoverMenuButton(list, ui.PopoverMenuButtonOptions{
			Placement: ui.Placement{Align: align}, Open: a.strip.menu[side],
		})
	})
}

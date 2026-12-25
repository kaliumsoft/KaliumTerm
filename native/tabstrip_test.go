package native

import (
	"context"
	"fmt"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const (
	leftLabel  = "More tabs to the left"
	rightLabel = "More tabs to the right"
)

func tabName(i int) string { return fmt.Sprintf("host-%02d", i) }

func addTab(a *nativeApp, i int) {
	info := sessionInfo{ID: tabName(i), Title: tabName(i), Interactive: true}
	a.w.sessions[info.ID] = &session{info: info}
	a.registerWithSettings(info, nil)
}

// tabsTester shows a window with n tabs, the first one active.
func tabsTester(t *testing.T, n int) (*nativeApp, *ui.Tester) {
	t.Helper()
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		for i := range n {
			addTab(a, i)
		}
		a.show(tabName(0))
	})
	settle(tt)
	return a, tt
}

// settle runs the frames that lay out and finish a smooth scroll.
func settle(tt *ui.Tester) {
	tt.Frame()
	tt.Advance(2 * time.Second)
	tt.Frame()
}

// arrows reports which arrows show: an invisible one is not told to
// assistive technology.
func arrows(tt *ui.Tester) (left, right bool) {
	_, left = tt.AccessByRole(ui.RoleButton, leftLabel)
	_, right = tt.AccessByRole(ui.RoleButton, rightLabel)
	if !left {
		_, left = tt.AccessByRole(ui.RoleMenuButton, leftLabel)
	}
	if !right {
		_, right = tt.AccessByRole(ui.RoleMenuButton, rightLabel)
	}
	return left, right
}

func wantArrows(t *testing.T, tt *ui.Tester, left, right bool) {
	t.Helper()
	if l, r := arrows(tt); l != left || r != right {
		t.Fatalf("arrows left %v right %v, want %v %v", l, r, left, right)
	}
}

func box(t *testing.T, tt *ui.Tester, label string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(label)
	if !ok {
		t.Fatalf("no %q: %q", label, tt.Texts())
	}
	return r
}

// inView reports whether the tab i is whole between the arrows.
func inView(t *testing.T, tt *ui.Tester, i int) bool {
	t.Helper()
	strip, tb := box(t, tt, "Sessions"), box(t, tt, "Close "+tabName(i))
	// The close button is at the trailing end of its tab.
	return tb.X+tb.W+8-tabWidth >= strip.X-1 && tb.X+tb.W+8 <= strip.X+strip.W+1
}

func TestTabsThatFitHaveNoArrows(t *testing.T) {
	a, tt := tabsTester(t, 3)
	wantArrows(t, tt, false, false)
	first := box(t, tt, "Close "+tabName(0))
	tt.Scroll(ui.Point{X: first.X - 40, Y: first.Y}, 0, 200)
	if a.strip.scroll.X() != 0 || box(t, tt, "Close "+tabName(0)) != first {
		t.Fatal("the wheel moved tabs that fit")
	}
	// The + button stays right after the strip, and the room after it drags
	// the window.
	strip, plus := box(t, tt, "Sessions"), box(t, tt, "New connection")
	if gap := plus.X - (strip.X + strip.W); gap < 0 || gap > 10 {
		t.Fatalf("+ is %v after the strip", gap)
	}
	tt.ClickAt(ui.Point{X: plus.X + plus.W + 60, Y: plus.Y + 5})
	if tt.WindowDrags() != 1 {
		t.Fatalf("window drags %d", tt.WindowDrags())
	}
}

// Around the width where the tabs just fit, the arrows must settle at once.
func TestTabArrowsSettleAtTheFittingWidth(t *testing.T) {
	a, tt := tabsTester(t, 5)
	a.update(func() { a.show(tabName(4)) })
	seen := [2]bool{}
	// Down to 900: without KaliumTerm's window buttons, as on macOS, more fits.
	for width := float32(1800); width > 900; width-- {
		tt.Resize(width, 700)
		tt.Frame()
		tt.Frame()
		left, right := arrows(tt)
		_, overflow := a.tabView()
		maxX := a.strip.scroll.MaxX()
		for range 3 {
			tt.Frame()
			l, r := arrows(tt)
			if l != left || r != right || a.strip.scroll.MaxX() != maxX {
				t.Fatalf("width %v does not settle", width)
			}
		}
		if overflow != (maxX > tabSlack) || overflow != (left || right) || !inView(t, tt, 4) {
			t.Fatalf("width %v: overflow %v, MaxX %v, arrows %v %v", width, overflow, maxX, left, right)
		}
		seen[map[bool]int{false: 0, true: 1}[overflow]] = true
	}
	if !seen[0] || !seen[1] {
		t.Fatalf("the widths did not cross the fitting one: %v", seen)
	}
}

func TestTabArrows(t *testing.T) {
	a, tt := tabsTester(t, 20)
	wantArrows(t, tt, false, true)
	strip := box(t, tt, "Sessions")

	// A click scrolls about a view, smoothly, and leaves the window alone.
	drags := tt.WindowDrags()
	if err := tt.Click(rightLabel); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	view, _ := a.tabView()
	if x := a.strip.scroll.X(); x < view-(tabWidth+tabGap)-1 || x > view {
		t.Fatalf("a click scrolled to %v of a view of %v", x, view)
	}
	if tt.WindowDrags() != drags || a.active.Peek() != tabName(0) {
		t.Fatal("a click on the arrow did more than scroll")
	}
	wantArrows(t, tt, true, true)
	if moved := box(t, tt, "Sessions"); moved != strip {
		t.Fatalf("the strip moved as the arrow came: %v, was %v", moved, strip)
	}

	for range 10 {
		if _, right := arrows(tt); right {
			if err := tt.Click(rightLabel); err != nil {
				t.Fatal(err)
			}
			settle(tt)
		}
	}
	wantArrows(t, tt, true, false)
	if x := a.strip.scroll.X(); x != a.strip.scroll.MaxX() || !inView(t, tt, 19) {
		t.Fatalf("at the end %v of %v", x, a.strip.scroll.MaxX())
	}
	// Where the arrow went, a press neither drags the window nor, twice,
	// opens a shell.
	s := box(t, tt, "Sessions")
	gone := ui.Point{X: s.X + s.W + 10, Y: s.Y + s.H - 10}
	tt.ClickAt(gone)
	if tt.WindowDrags() != drags {
		t.Fatal("the empty arrow place drags the window")
	}
	tt.ClickCount(gone, 2)
	if tt.WindowDrags() != drags || tt.TitleBarDoubleClicks() != 0 || len(a.tabs.Peek()) != 20 {
		t.Fatal("the empty arrow place acted on the title bar")
	}
	if err := tt.Click(leftLabel); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	wantArrows(t, tt, true, true)
}

func TestTabsWheel(t *testing.T) {
	a, tt := tabsTester(t, 20)
	s := box(t, tt, "Sessions")
	at := ui.Point{X: s.X + s.W/2, Y: s.Y + s.H - 10}
	check := func(want float32) {
		t.Helper()
		settle(tt)
		if got := a.strip.scroll.X(); got != want {
			t.Fatalf("scrolled to %v, want %v", got, want)
		}
	}
	tt.Scroll(at, 0, 100) // a touchpad, upright
	check(100)
	tt.Scroll(at, 50, 3) // sideways
	check(150)
	tt.SendScroll(at, ui.ScrollEvent{DY: 40, Mods: ui.Shift})
	check(190)
	// Notches on their way add up.
	tt.SendScroll(at, ui.ScrollEvent{DY: 40})
	tt.SendScroll(at, ui.ScrollEvent{DY: 40})
	check(270)
	tt.Scroll(at, 0, -1000)
	check(0)
	// Scrolling away from the active tab stays.
	tt.Scroll(at, 0, 600)
	check(600)
	a.update(func() { addTab(a, 20) })
	check(600)
}

func TestTabArrowHold(t *testing.T) {
	a, tt := tabsTester(t, 20)
	center := func(label string) ui.Point { return box(t, tt, label).Center() }
	menu := func() (items []string) {
		for _, n := range tt.AccessAll() {
			if n.Role == ui.RoleMenuItem {
				items = append(items, n.Name)
			}
		}
		return items
	}
	hidden := func(side tabSide) (names []string) {
		for i := range 20 {
			if strip, x := box(t, tt, "Sessions"), a.strip.scroll.X(); side == tabsRight && float32(i*(tabWidth+tabGap)+tabWidth) > x+strip.W+1 ||
				side == tabsLeft && float32(i*(tabWidth+tabGap)) < x-1 {
				names = append(names, tabName(i))
			}
		}
		return names
	}

	// Let go early, or dragged off, the hold is off.
	p := center(rightLabel)
	tt.PressButton(p, 0, 1)
	tt.Advance(tabHold / 2)
	tt.ReleaseButton(p, 0)
	tt.Advance(tabHold)
	if len(menu()) != 0 {
		t.Fatal("a short press listed the tabs")
	}
	settle(tt)
	if a.strip.scroll.X() == 0 {
		t.Fatal("a short press did not scroll")
	}
	tt.Scroll(center("Sessions"), 0, -10000)
	settle(tt)
	p = center(rightLabel)
	tt.PressButton(p, 0, 1)
	tt.MoveTo(ui.Point{X: p.X, Y: p.Y + 200})
	tt.Advance(2 * tabHold)
	tt.ReleaseButton(ui.Point{X: p.X, Y: p.Y + 200}, 0)
	if len(menu()) != 0 || a.strip.scroll.X() != 0 {
		t.Fatal("a press dragged off acted")
	}

	// Held, it lists the hidden tabs, and letting go neither scrolls nor
	// closes the list.
	want := hidden(tabsRight)
	tt.PressButton(p, 0, 1)
	tt.Advance(tabHold + 50*time.Millisecond)
	tt.ReleaseButton(p, 0)
	settle(tt)
	if got := menu(); !slices.Equal(got, want) || len(want) == 0 || a.strip.scroll.X() != 0 {
		t.Fatalf("menu %q, want %q, scrolled %v", got, want, a.strip.scroll.X())
	}
	if err := tt.Click(want[len(want)-2]); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if a.active.Peek() != want[len(want)-2] || !inView(t, tt, 18) || len(menu()) != 0 {
		t.Fatalf("picked %q, menu %q", a.active.Peek(), menu())
	}

	// Right click and the keyboard list them too.
	want = hidden(tabsLeft)
	if err := tt.RightClick(leftLabel); err != nil {
		t.Fatal(err)
	}
	if got := menu(); !slices.Equal(got, want) {
		t.Fatalf("right click menu %q, want %q", got, want)
	}
	tt.Key(0, ui.KeyEscape)
	if err := tt.Focus(leftLabel); err != nil {
		t.Fatal(err)
	}
	tt.Key(0, ui.KeyDown)
	tt.Frame()
	if got := menu(); !slices.Equal(got, want) {
		t.Fatalf("keyboard menu %q, want %q", got, want)
	}
	// Picking the active tab, hidden, brings it back.
	tt.Key(0, ui.KeyEscape)
	tt.Scroll(center("Sessions"), 0, -10000)
	settle(tt)
	p = center(rightLabel)
	tt.PressButton(p, 0, 1)
	tt.Advance(tabHold + 50*time.Millisecond)
	tt.ReleaseButton(p, 0)
	if err := tt.Click(a.active.Peek()); err != nil {
		t.Fatal(err)
	}
	settle(tt)
	if !inView(t, tt, 18) {
		t.Fatal("the active tab picked from the list did not come into view")
	}
}

func TestActiveTabComesIntoView(t *testing.T) {
	a, tt := tabsTester(t, 20)
	step := func(what string, i int, fn func()) {
		t.Helper()
		a.update(fn)
		settle(tt)
		if a.active.Peek() != tabName(i) || !inView(t, tt, i) {
			t.Fatalf("%s: active %q at %v is not in view", what, a.active.Peek(), a.strip.scroll.X())
		}
	}
	step("show the last", 19, func() { a.show(tabName(19)) })
	step("show the first", 0, func() { a.show(tabName(0)) })
	step("a new tab", 20, func() { addTab(a, 20); a.show(tabName(20)) })
	step("closing it", 0, func() { a.removeTab(a.tab(tabName(20))) })
	step("show one in the middle", 9, func() { a.show(tabName(9)) })
	b := a.openWindow(nil)
	other := ui.NewTester(b.view, 1100, 700)
	t.Cleanup(other.Close)
	b.update(func() {
		for i := 30; i < 45; i++ {
			addTab(b, i)
		}
		b.show(tabName(30))
	})
	settle(other)
	a.update(func() { a.moveTab(a.tab(tabName(9)), b, nil) })
	settle(tt)
	settle(other)
	if b.active.Peek() != tabName(9) || !inView(t, other, 9) {
		t.Fatalf("a tab moved in is not in view: %q", b.active.Peek())
	}
}

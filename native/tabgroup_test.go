package native

import (
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// sameTitles opens a window of sessions that all have the title "host" and a
// command line, which takes the keyboard.
func sameTitles(t *testing.T, names ...string) (*nativeApp, *dropTester) {
	a, d := dropApp(t, names...)
	a.update(func() {
		for _, tb := range a.tabs.Peek() {
			tb.title.Set("host")
			tb.info.Interactive = false
			tb.command.Set("in " + tb.id)
		}
		a.version.Set(1)
	})
	d.Frame()
	return a, d
}

// tabsShown are the tabs as assistive technology reads them, in strip order.
func (d *dropTester) tabsShown() (out []ui.AccessInfo) {
	for _, n := range d.AccessAll() {
		if n.Role == ui.RoleTab {
			out = append(out, n)
		}
	}
	return out
}

// wantKeyboard checks that only the tab id is lit, that it is the target and
// that the Layout glyph follows.
func (d *dropTester) wantKeyboard(id string) {
	d.t.Helper()
	d.Frame()
	var lit []string
	for i, n := range d.tabsShown() {
		if n.Checked || n.Selected {
			lit = append(lit, d.a.tabs.Peek()[i].id)
		}
	}
	if !slices.Equal(lit, []string{id}) || d.a.target().id != id {
		d.t.Fatalf("lit %v, target %q, want %q", lit, d.a.target().id, id)
	}
}

func (d *dropTester) typed() string {
	d.t.Helper()
	for _, n := range d.AccessAll() {
		if n.Focused {
			return n.Value
		}
	}
	return ""
}

func TestKeyboardTab(t *testing.T) {
	a, d := sameTitles(t, "one", "two", "three", "four")
	d.wantKeyboard("one") // alone
	a.update(func() {
		a.placeBeside("one", "two", false, false)
		a.placeBeside("two", "three", false, false)
	})
	d.wantKeyboard("three")
	tree, made := a.tree("one"), len(d.Remakes())
	glyph := func() string {
		_, fill := layoutGlyph(a.shownTree(), a.keyboardID(), 18, 16)
		return fill.String()
	}
	seen := map[string]bool{}
	for _, id := range []string{"one", "two", "three"} {
		if err := d.Click("Command for host"); err != nil {
			t.Fatal(err)
		}
		d.ClickAt(d.at3(id))
		d.wantKeyboard(id)
		seen[glyph()] = true
	}
	if len(seen) != 3 || a.tree("one") != tree {
		t.Fatalf("glyph fills %v", seen)
	}
	// A click on a tab moves the keyboard to its pane.
	for _, i := range []int{0, 2, 1} {
		d.ClickAt(d.tabsShown()[i].Bounds.Center())
		id := a.tabs.Peek()[i].id
		d.wantKeyboard(id)
		if d.typed() != "in "+id {
			t.Fatalf("the keyboard is in %q, want the pane of %q", d.typed(), id)
		}
	}
	// Nor does a tab moved in the title bar, which leaves the keyboard be.
	// Dragging a tab takes the keyboard from nowhere; the drop, which the
	// Tester cannot deliver from a system drag, moves it in the strip.
	from := d.onTab("four", 0.3)
	d.Drag(from, d.onTab("one", 0.2))
	if d.DataDrag() == nil {
		t.Fatal("no drag")
	}
	d.FinishDataDrag(transfer.Result{Canceled: true, Escaped: true})
	if d.typed() != "in two" {
		t.Fatalf("dragging a tab took the keyboard to %q", d.typed())
	}
	(&draggedTab{t: a.tab("four"), to: a, at: a.tab("one")}).finish(transfer.Result{})
	wantTabs(t, a, "four one two three")
	d.wantKeyboard("two")
	if d.typed() != "in two" {
		t.Fatalf("the keyboard went to %q", d.typed())
	}
	for _, r := range d.Remakes()[made:] {
		t.Errorf("moving the keyboard remade %d elements at %s (%s)", r.Made, r.At, r.Cause)
	}
	// Closing the focused pane, then coming back to the group.
	a.update(func() { a.closeTab(a.tab("two")) })
	d.Frame()
	d.wantKeyboard(a.active.Peek())
	a.update(func() { a.show("four") })
	d.wantKeyboard("four")
	a.update(func() { a.show("three") })
	d.wantKeyboard("three")
}

// at3 is a point in the command line of the pane of id, one of panes side by side.
func (d *dropTester) at3(id string) ui.Point {
	d.t.Helper()
	ids := d.a.tree(id).ids()
	var inputs []ui.AccessInfo
	for _, n := range d.AccessAll() {
		if n.Name == "Command for host" && n.Value != "" {
			inputs = append(inputs, n)
		}
	}
	return inputs[slices.Index(ids, id)].Bounds.Center()
}

// onTab is a point of the tab id, x of the way along it.
func (d *dropTester) onTab(id string, x float32) ui.Point {
	d.t.Helper()
	r := d.tabsShown()[slices.IndexFunc(d.a.tabs.Peek(), func(t *tab) bool { return t.id == id })].Bounds
	return ui.Point{X: r.X + r.W*x, Y: r.Y + r.H/2}
}

func wantTabs(t *testing.T, a *nativeApp, want string) {
	t.Helper()
	if got := tabNames(a); got != want {
		t.Fatalf("tabs %q, want %q", got, want)
	}
}

func TestGroupTabsStayTogether(t *testing.T) {
	a, d := dropApp(t, "a", "x", "b", "c", "y", "z")
	a.update(func() {
		a.placeBeside("a", "b", false, false)
		a.placeBeside("b", "c", false, false)
	})
	d.Resize(1700, 720) // room for every tab
	d.Frame()
	wantTabs(t, a, "a b c x y z")
	a.update(func() { a.placeBeside("y", "z", true, true) })
	d.Frame()
	wantTabs(t, a, "a b c x z y")

	a.update(func() { a.swapPanes("c", "a") })
	d.Frame()
	wantTabs(t, a, "c b a x z y")
	a.update(func() { a.show("a"); a.splitActive("vertical") })
	d.Frame()
	wantTabs(t, a, "c b a x z y")

	// A tab from outside goes before or after a group, never into it.
	d.drop(a, "x", d.onTab("c", 0.5))
	wantTabs(t, a, "x c b a z y")
	d.drop(a, "x", d.onTab("a", 0.5))
	wantTabs(t, a, "c b a x z y")
	// A lone tab takes the place of another, as before.
	d.drop(a, "x", d.onTab("y", 0.5))
	wantTabs(t, a, "c b a z y x")
	// On a tab of its group, the panes swap.
	d.drop(a, "c", d.onTab("a", 0.5))
	wantTabs(t, a, "a b c z y x")
	wantShape(t, a, "c", "(a/(b/c))")

	// New and duplicated sessions go to the end.
	a.update(func() { addSessions(a, "new") })
	d.Frame()
	wantTabs(t, a, "a b c z y x new")

	// Closing and dissolving.
	a.update(func() { a.closeTab(a.tab("b")) })
	d.Frame()
	wantTabs(t, a, "a c z y x new")
	a.update(func() { a.showAlone("a") })
	d.Frame()
	wantTabs(t, a, "a c z y x new")
}

func TestTabDroppedOutOfItsGroup(t *testing.T) {
	a, d := dropApp(t, "a", "b", "c", "x", "y", "z")
	a.update(func() {
		a.placeBeside("a", "b", false, false)
		a.placeBeside("b", "c", false, false)
		a.placeBeside("y", "z", false, false)
		a.show("b")
	})
	d.Resize(1700, 720) // room for every tab
	d.Frame()
	wantTabs(t, a, "a b c x y z")
	moved := a.tab("b")

	// Out of three, on a lone tab: two remain on screen.
	d.drop(a, "b", d.onTab("x", 0.8))
	wantTabs(t, a, "a c x b y z")
	wantShape(t, a, "a", "(a|c)")
	if a.tree("b") != nil || a.tab("b") != moved || !a.visible("c") {
		t.Fatal("the tab taken out is still grouped, or lost")
	}
	a.update(func() { a.show("b") })
	d.Frame()
	wantShape(t, a, "b", "")

	// On a tab of another group: before or after it.
	a.update(func() { a.show("a") })
	d.Frame()
	d.drop(a, "a", d.onTab("y", 0.5))
	wantTabs(t, a, "c x b a y z")
	wantShape(t, a, "c", "")
	if a.tree("a") != nil || a.tree("y").count() != 2 {
		t.Fatal("the group of two did not end, or the tab joined another")
	}

	// Out of two, on the empty title bar: no group is left.
	a.update(func() { a.show("y") })
	d.Frame()
	plus, _ := d.Find("New connection")
	empty := ui.Point{X: plus.X + plus.W + 40, Y: plus.Y + plus.H/2}
	d.drop(a, "y", empty)
	wantTabs(t, a, "c x b a z y")
	wantShape(t, a, "z", "")
	if len(a.layouts.Peek()) != 0 || len(a.group.windows) != 1 {
		t.Fatal("a group of one, or a new window")
	}
	// A lone tab dropped there stays.
	d.drop(a, "c", empty)
	wantTabs(t, a, "c x b a z y")
}

func TestTabMovedInFromAWindowStaysOutOfGroups(t *testing.T) {
	a, d := dropApp(t, "a", "b")
	a.update(func() { a.placeBeside("a", "b", false, false) })
	d.Frame()
	other := a.openWindow(nil)
	od := newDropTester(t, other)
	other.update(func() { addSessions(other, "x"); other.show("x") })
	od.Frame()
	(&draggedTab{t: other.tab("x"), to: a, at: a.tab("b")}).finish(transfer.Result{})
	od.Frame()
	d.Frame()
	wantTabs(t, a, "x a b")
}

// A dialog that moves the keyboard to another pane keeps it there once closed.
func TestSessionsDialogMovesKeyboard(t *testing.T) {
	a, d := dropApp(t, "one", "two")
	a.update(func() {
		for _, tb := range a.tabs.Peek() {
			tb.info.Interactive = false
			tb.command.Set("in " + tb.id)
		}
		a.placeBeside("one", "two", false, false)
	})
	d.Frame()
	if err := d.Click("Command for one"); err != nil {
		t.Fatal(err)
	}
	a.update(func() { a.sessionsOpen.Set(true) })
	d.Frame()
	if err := d.Click("Open two"); err != nil {
		t.Fatal(err)
	}
	d.Advance(time.Second)
	d.Frame()
	if d.typed() != "in two" || a.target().id != "two" {
		t.Fatalf("keyboard %q, target %q", d.typed(), a.target().id)
	}
}

// A pane's tab picked from the list of those scrolled out takes the keyboard.
func TestHiddenTabsListMovesKeyboard(t *testing.T) {
	a, d := dropApp(t, "one", "two", "three", "four", "five", "six")
	a.update(func() {
		for _, tb := range a.tabs.Peek() {
			tb.info.Interactive = false
			tb.command.Set("in " + tb.id)
		}
		a.placeBeside("one", "six", false, false)
		a.tabs.Set(append(a.tabs.Peek()[:1], append(slices.Clone(a.tabs.Peek()[2:]), a.tabs.Peek()[1])...))
		a.show("one")
	})
	d.Resize(800, 720)
	d.Advance(time.Second)
	d.Frame()
	if err := d.Click("Command for one"); err != nil {
		t.Fatal(err)
	}
	if err := d.RightClick(rightLabel); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(d.AccessAll(), func(n ui.AccessInfo) bool { return n.Role == ui.RoleMenuItem && n.Name == "six" })
	if i < 0 {
		t.Fatalf("six is not listed: %q", d.Texts())
	}
	d.ClickAt(d.AccessAll()[i].Bounds.Center())
	d.Advance(time.Second)
	d.Frame()
	if d.typed() != "in six" || a.target().id != "six" {
		t.Fatalf("keyboard %q, target %q", d.typed(), a.target().id)
	}
}

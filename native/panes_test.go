package native

import (
	"context"
	"fmt"
	"image"
	"slices"
	"strings"
	"testing"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
)

// shape writes a tree as "(a|b)" side by side and "(a/b)" stacked.
func shape(n *paneNode) string {
	if n == nil {
		return ""
	}
	if n.first == nil {
		return n.id
	}
	sep := "|"
	if n.vertical {
		sep = "/"
	}
	return "(" + shape(n.first) + sep + shape(n.second) + ")"
}

func TestPaneTree(t *testing.T) {
	tree := (&paneNode{id: "a"}).splitAt("a", "b", false, false).splitAt("b", "c", true, true)
	if got := shape(tree); got != "(a|(c/b))" || tree.firstID() != "a" {
		t.Fatal(got)
	}
	tree.ratio.Set(30)
	for id, want := range map[string]string{"a": "(c/b)", "b": "(a|c)", "c": "(a|b)", "x": "(a|(c/b))"} {
		got := tree.without(id)
		if shape(got) != want {
			t.Errorf("without %s: %s, want %s", id, shape(got), want)
		}
		if (id == "b" || id == "c") && got.ratio != tree.ratio {
			t.Errorf("without %s: the outer split lost its size", id)
		}
	}
	if (&paneNode{id: "a"}).without("a") != nil || tree.without("x") != tree {
		t.Error("removing the last pane, or none")
	}
}

func TestDropSide(t *testing.T) {
	r := ui.Rect{X: 100, Y: 100, W: 1000, H: 200}
	for _, c := range []struct {
		x, y             float32
		vertical, before bool
	}{
		{150, 200, false, true},
		{1050, 200, false, false},
		{600, 110, true, true},
		{600, 290, true, false},
		// 200 DIPs from the left, a fifth, is farther than 20 from the top, a tenth.
		{300, 120, true, true},
		{150, 150, false, true},
	} {
		if vertical, before := dropSide(r, ui.Point{X: c.x, Y: c.y}); vertical != c.vertical || before != c.before {
			t.Errorf("at %v,%v: vertical %v before %v", c.x, c.y, vertical, before)
		}
	}
}

// dropTester shows a under a source to drag from, since the Tester delivers
// no drop of a system drag: the source drags a tab within the view.
type dropTester struct {
	*ui.Tester
	t     *testing.T
	a     *nativeApp
	drag  *draggedTab
	start ui.Point
}

func newDropTester(t *testing.T, a *nativeApp) *dropTester {
	d := &dropTester{t: t, a: a, start: ui.Point{X: 20, Y: 10}}
	d.Tester = ui.NewTester(func() {
		ui.Column().Style(fillStyle).Children(func() {
			ui.Box().Style(s.Height(20), s.Width(s.Fill)).Label("source").DragFrom(func() any { return d.drag })
			ui.Box().Style(s.Grow(1), s.Width(s.Fill), s.MinHeight(0)).Children(a.view)
		})
	}, 1100, 720)
	t.Cleanup(d.Close)
	return d
}

// at is a point of the pane of id, in fractions of its size.
func (d *dropTester) at(id string, x, y float32) ui.Point {
	d.t.Helper()
	// The tab of the same name comes first; the pane is the larger.
	var r ui.Rect
	for _, n := range d.AccessAll() {
		if n.Name == id && n.Bounds.H > r.H {
			r = n.Bounds
		}
	}
	if r.H < 100 {
		d.t.Fatalf("no pane %q", id)
	}
	return ui.Point{X: r.X + r.W*x, Y: r.Y + r.H*y}
}

// over holds the tab id of from over p.
func (d *dropTester) over(from *nativeApp, id string, p ui.Point) {
	d.drag = &draggedTab{t: from.tab(id)}
	d.PressButton(d.start, 0, 1)
	d.MoveTo(ui.Point{X: d.start.X + 40, Y: d.start.Y})
	d.MoveTo(p)
	d.Frame()
}

func (d *dropTester) drop(from *nativeApp, id string, p ui.Point) {
	d.over(from, id, p)
	d.ReleaseButton(p, 0)
	d.drag.finish(transfer.Result{})
	d.Frame()
}

func dropApp(t *testing.T, names ...string) (*nativeApp, *dropTester) {
	w := &workspace{ctx: context.Background(), sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	d := newDropTester(t, a)
	a.update(func() {
		addSessions(a, names...)
		a.show(names[0])
	})
	d.Frame()
	return a, d
}

func addSessions(a *nativeApp, names ...string) {
	for _, id := range names {
		info := sessionInfo{ID: id, Title: id, Interactive: true}
		a.w.sessions[id] = &session{info: info, cancel: func() {}}
		a.registerWithSettings(info, nil)
	}
}

func wantShape(t *testing.T, a *nativeApp, active, want string) {
	t.Helper()
	if got := shape(a.tree(active)); got != want || a.active.Peek() != active {
		t.Fatalf("active %q in %q, want %q in %q", a.active.Peek(), got, active, want)
	}
}

func TestDropTabOnEachSide(t *testing.T) {
	for _, c := range []struct {
		x, y float32
		want string
	}{
		{0.1, 0.5, "(two|one)"},
		{0.9, 0.5, "(one|two)"},
		{0.5, 0.1, "(two/one)"},
		{0.5, 0.9, "(one/two)"},
	} {
		t.Run(c.want, func(t *testing.T) {
			a, d := dropApp(t, "one", "two")
			d.drop(a, "two", d.at("one", c.x, c.y))
			wantShape(t, a, "two", c.want)
			if a.target().id != "two" || a.tree("two").ratio.Peek() != 50 || len(a.tabs.Peek()) != 2 {
				t.Fatal("the dropped tab is not focused in an even split")
			}
		})
	}
}

func TestDropPreview(t *testing.T) {
	a, d := dropApp(t, "one", "two")
	left, right := d.at("one", 0.25, 0.7), d.at("one", 0.75, 0.7)
	pixel := func(p ui.Point) string { return fmt.Sprint(d.Image().At(int(p.X), int(p.Y))) }
	plain := pixel(left)
	if pixel(right) != plain {
		t.Fatal("the pane is not plain")
	}
	d.over(a, "two", d.at("one", 0.1, 0.5))
	if pixel(left) == plain || pixel(right) != plain {
		t.Fatal("the left half is not highlighted")
	}
	d.MoveTo(d.at("one", 0.9, 0.5))
	d.Frame()
	if pixel(left) != plain || pixel(right) == plain {
		t.Fatal("the highlight did not follow the pointer")
	}
	d.Key(0, ui.KeyEscape)
	d.Frame()
	if pixel(right) != plain {
		t.Fatal("Escape left the highlight")
	}
	d.ReleaseButton(right, 0)
	d.over(a, "one", d.at("one", 0.1, 0.5))
	if pixel(left) != plain {
		t.Fatal("a tab over its own pane shows a preview")
	}
}

func TestDropOnOwnPane(t *testing.T) {
	a, d := dropApp(t, "one", "two")
	d.drop(a, "one", d.at("one", 0.9, 0.5))
	if d.drag.to != a {
		t.Fatal("the drop was refused, which would open a window")
	}
	wantShape(t, a, "one", "")
	if len(a.group.windows) != 1 || tabNames(a) != "one two" {
		t.Fatalf("%d windows, tabs %q", len(a.group.windows), tabNames(a))
	}
}

func TestNestedPanes(t *testing.T) {
	a, d := dropApp(t, "one", "two", "three", "four")
	d.drop(a, "two", d.at("one", 0.9, 0.5))
	a.tree("one").ratio.Set(60)
	d.drop(a, "three", d.at("two", 0.5, 0.9))
	wantShape(t, a, "three", "(one|(two/three))")
	if a.tree("one").ratio.Peek() != 60 {
		t.Fatal("splitting a pane resized another")
	}

	// A tab outside the group shows alone; a grouped one brings all back.
	a.update(func() { a.show("four") })
	d.Frame()
	wantShape(t, a, "four", "")
	if a.visible("one") {
		t.Fatal("the group still shows")
	}
	a.update(func() { a.show("one") })
	d.Frame()
	wantShape(t, a, "one", "(one|(two/three))")
	if a.target().id != "one" {
		t.Fatal("the clicked tab's pane is not focused")
	}
	// The active tab again, after another pane was used.
	d.ClickAt(d.at("two", 0.5, 0.5))
	if a.target().id != "two" {
		t.Fatal("pressing a pane did not focus it")
	}
	a.update(func() { a.show("one") })
	d.Frame()
	if a.target().id != "one" {
		t.Fatal("clicking the active tab did not focus its pane")
	}

	// A pane moved within its group, then removed ones collapse.
	d.drop(a, "three", d.at("one", 0.1, 0.5))
	wantShape(t, a, "three", "((three|one)|two)")
	a.update(func() { a.closeTab(a.tab("three")) })
	d.Frame()
	wantShape(t, a, "one", "(one|two)")
	a.update(func() { a.showAlone("two") })
	d.Frame()
	wantShape(t, a, "two", "")
	if len(a.layouts.Peek()) != 0 {
		t.Fatal("Show one pane kept the group")
	}
}

func TestDropOnPaneOfAnotherWindow(t *testing.T) {
	a, d := dropApp(t, "one", "two", "three")
	d.drop(a, "two", d.at("one", 0.9, 0.5))
	b := a.openWindow(nil)
	other := newDropTester(t, b)
	b.update(func() {
		addSessions(b, "four")
		b.show("four")
	})
	other.Frame()

	moved := a.tab("two")
	other.drop(a, "two", other.at("four", 0.5, 0.1))
	d.Frame()
	other.Frame()
	wantShape(t, b, "two", "(two/four)")
	wantShape(t, a, "one", "")
	if b.tab("two") != moved || moved.app != b || tabNames(a) != "one three" || b.target() != moved {
		t.Fatalf("tabs %q and %q", tabNames(a), tabNames(b))
	}
	// A window left without tabs closes.
	other.drop(a, "one", other.at("four", 0.1, 0.5))
	d.Frame()
	other.Frame()
	wantShape(t, b, "one", "(two/(one|four))")
	other.drop(a, "three", other.at("four", 0.9, 0.5))
	d.Frame()
	other.Frame()
	if len(a.group.windows) != 1 || a.group.windows[0] != b {
		t.Fatal("the emptied window did not close")
	}
}

func TestLayoutGlyph(t *testing.T) {
	two := (&paneNode{id: "a"}).splitAt("a", "b", false, false)
	three := two.splitAt("b", "c", true, false)
	uneven := (&paneNode{id: "a"}).splitAt("a", "b", false, false)
	uneven.ratio.Set(20)
	// Halved five times over: only what stays legible is drawn.
	deep := (&paneNode{id: "0"})
	for i := range 5 {
		deep = deep.splitAt(fmt.Sprint(i), fmt.Sprint(i+1), false, false)
	}
	r := image.Rect
	for _, c := range []struct {
		name   string
		tree   *paneNode
		active string
		lines  []image.Rectangle
		fill   image.Rectangle
	}{
		{"one pane", nil, "a", nil, image.Rectangle{}},
		{"side by side", two, "b", []image.Rectangle{r(9, 1, 10, 15)}, r(10, 1, 17, 15)},
		{"nested", three, "c", []image.Rectangle{r(9, 1, 10, 15), r(10, 8, 17, 9)}, r(10, 9, 17, 15)},
		{"at its ratio", uneven, "a", []image.Rectangle{r(4, 1, 5, 15)}, r(1, 1, 4, 15)},
		{"deep", deep, "5", []image.Rectangle{r(9, 1, 10, 15), r(13, 1, 14, 15)}, r(14, 1, 17, 15)},
	} {
		lines, fill := layoutGlyph(c.tree, c.active, 18, 16)
		if !slices.Equal(lines, c.lines) || fill != c.fill {
			t.Errorf("%s: lines %v fill %v, want %v %v", c.name, lines, fill, c.lines, c.fill)
		}
	}
}

func TestLayoutButtonFollowsSplit(t *testing.T) {
	a, d := dropApp(t, "one", "two")
	glyph := func() string {
		r, ok := d.Find("Layout")
		if !ok {
			t.Fatal("no Layout button")
		}
		img := d.Image()
		var b strings.Builder
		for y := int(r.Y); y < int(r.Y+r.H); y++ {
			for x := int(r.X); x < int(r.X+r.W); x++ {
				fmt.Fprint(&b, img.At(x, y))
			}
		}
		return b.String()
	}
	plain := glyph()
	d.drop(a, "two", d.at("one", 0.9, 0.5))
	d.MoveTo(ui.Point{X: 500, Y: 500})
	d.Frame()
	split := glyph()
	if split == plain {
		t.Fatal("the button did not follow the split")
	}
	a.tree("one").ratio.Set(70)
	d.Frame()
	if glyph() == split {
		t.Fatal("the button did not follow the ratio")
	}
	if err := d.Hover("Layout"); err != nil {
		t.Fatal(err)
	}
	d.Advance(2 * time.Second)
	d.Frame()
	if !d.HasText("Split and layout (2 panes)") {
		t.Fatalf("tooltip: %q", d.Texts())
	}
	a.update(func() { a.showAlone("one") })
	d.MoveTo(ui.Point{X: 500, Y: 500})
	d.Frame()
	if glyph() != plain {
		t.Fatal("one pane is not a plain frame again")
	}
}

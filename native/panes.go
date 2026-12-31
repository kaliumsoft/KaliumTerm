package native

import (
	"fmt"
	"image"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// paneNode is a node of a group of tabs shown together: a pane showing the
// tab id, or a split of first and second. Nodes never change once made, so
// that a changed layout is a new root; its splits keep their ratio signals.
type paneNode struct {
	id            string
	vertical      bool // first above second, else beside it
	ratio         *ui.Signal[float32]
	first, second *paneNode // both nil in a pane
}

func (n *paneNode) has(id string) bool {
	if n.first == nil {
		return n.id == id
	}
	return n.first.has(id) || n.second.has(id)
}

func (n *paneNode) firstID() string {
	if n.first == nil {
		return n.id
	}
	return n.first.firstID()
}

// with returns n with the given children, n itself when they are its own.
func (n *paneNode) with(first, second *paneNode) *paneNode {
	if first == n.first && second == n.second {
		return n
	}
	c := *n
	c.first, c.second = first, second
	return &c
}

// without returns n without the pane of id, whose sibling takes its place,
// or nil when nothing is left.
func (n *paneNode) without(id string) *paneNode {
	if n.first == nil {
		if n.id == id {
			return nil
		}
		return n
	}
	first, second := n.first.without(id), n.second.without(id)
	if first == nil {
		return second
	}
	if second == nil {
		return first
	}
	return n.with(first, second)
}

// splitAt returns n with the pane of beside split in two, the new one
// showing added above or left of it if before.
func (n *paneNode) splitAt(beside, added string, vertical, before bool) *paneNode {
	if n.first != nil {
		return n.with(n.first.splitAt(beside, added, vertical, before), n.second.splitAt(beside, added, vertical, before))
	}
	if n.id != beside {
		return n
	}
	first, second := n, &paneNode{id: added}
	if before {
		first, second = second, first
	}
	return &paneNode{vertical: vertical, ratio: ui.NewSignal[float32](50), first: first, second: second}
}

func (n *paneNode) count() int {
	if n.first == nil {
		return 1
	}
	return n.first.count() + n.second.count()
}

// swapped returns n with the tabs x and y in each other's pane.
func (n *paneNode) swapped(x, y string) *paneNode {
	if n.first != nil {
		return n.with(n.first.swapped(x, y), n.second.swapped(x, y))
	}
	switch n.id {
	case x:
		return &paneNode{id: y}
	case y:
		return &paneNode{id: x}
	}
	return n
}

func (n *paneNode) ids() []string {
	if n.first == nil {
		return []string{n.id}
	}
	return append(n.first.ids(), n.second.ids()...)
}

// runs reports whether every split of n is vertical, or every one is not.
func (n *paneNode) runs(vertical bool) bool {
	return n.first == nil || n.vertical == vertical && n.first.runs(vertical) && n.second.runs(vertical)
}

// evenPanes shows ids in one row, or one column if vertical, all the same
// size. The tree is balanced, which keeps every ratio within what splitView
// allows.
func evenPanes(ids []string, vertical bool) *paneNode {
	if len(ids) == 1 {
		return &paneNode{id: ids[0]}
	}
	half := len(ids) / 2
	return &paneNode{vertical: vertical, ratio: ui.NewSignal(100 * float32(half) / float32(len(ids))),
		first: evenPanes(ids[:half], vertical), second: evenPanes(ids[half:], vertical)}
}

// arrange puts the panes of tree in one row, or one column if vertical. A
// group already so keeps its sizes.
func (a *nativeApp) arrange(tree *paneNode, vertical bool) {
	if !tree.runs(vertical) {
		a.setTree(tree, evenPanes(tree.ids(), vertical))
	}
}

// swapPanes swaps the panes of the tabs id and other of a group, and leaves
// id active and typed in.
func (a *nativeApp) swapPanes(id, other string) {
	if tree := a.tree(id); tree != nil && tree.has(other) {
		a.setTree(tree, tree.swapped(id, other))
		a.show(id)
	}
}

// shownTree is the group the window shows, nil when one tab shows alone. It is
// tracked, unlike tree.
func (a *nativeApp) shownTree() *paneNode {
	active := a.active.Get()
	for _, n := range a.layouts.Get() {
		if n.has(active) {
			return n
		}
	}
	return nil
}

// tree is the group holding the tab id, nil when it shows alone.
func (a *nativeApp) tree(id string) *paneNode {
	for _, n := range a.layouts.Peek() {
		if n.has(id) {
			return n
		}
	}
	return nil
}

// visible reports whether the tab id shows in a pane.
func (a *nativeApp) visible(id string) bool {
	active := a.active.Get()
	return id == active || slices.ContainsFunc(a.layouts.Get(), func(n *paneNode) bool { return n.has(active) && n.has(id) })
}

// setTree puts next in the place of old, either of which may be nil. A single
// pane is no group.
func (a *nativeApp) setTree(old, next *paneNode) {
	trees := slices.DeleteFunc(slices.Clone(a.layouts.Peek()), func(n *paneNode) bool { return n == old })
	if next != nil && next.first != nil {
		trees = append(trees, next)
	}
	a.layouts.Set(trees)
	a.gather(old, next)
}

// gather keeps the tabs of each group side by side in the title bar, in pane
// order, where the first of them is. Those that left the group old for next
// go right after it.
func (a *nativeApp) gather(old, next *paneNode) {
	tabs := slices.Clone(a.tabs.Peek())
	if old != nil && next != nil && next.first != nil {
		left := func(t *tab) bool { return old.has(t.id) && !next.has(t.id) }
		if i := slices.IndexFunc(tabs, left); i >= 0 {
			var gone []*tab
			for _, t := range tabs {
				if left(t) {
					gone = append(gone, t)
				}
			}
			tabs = slices.DeleteFunc(tabs, left)
			end := 0
			for i, t := range tabs {
				if next.has(t.id) {
					end = i + 1
				}
			}
			tabs = slices.Insert(tabs, end, gone...)
		}
	}
	gathered := make([]*tab, 0, len(tabs))
	for _, t := range tabs {
		if !slices.Contains(gathered, t) {
			gathered = append(gathered, a.block(t)...)
		}
	}
	if !slices.Equal(gathered, a.tabs.Peek()) {
		a.tabs.Set(gathered)
	}
}

// block is what moves in the title bar with t: the tabs of its group in pane
// order, else t alone.
func (a *nativeApp) block(t *tab) []*tab {
	tree := a.tree(t.id)
	if tree == nil {
		return []*tab{t}
	}
	var out []*tab
	for _, id := range tree.ids() {
		if other := a.tab(id); other != nil {
			out = append(out, other)
		}
	}
	return out
}

// groupPlace reports whether the tab id is in a group, and first or last of
// it. It is tracked.
func (a *nativeApp) groupPlace(id string) (in, first, last bool) {
	for _, n := range a.layouts.Get() {
		if n.has(id) {
			ids := n.ids()
			return true, ids[0] == id, ids[len(ids)-1] == id
		}
	}
	return false, false, false
}

// pastMiddle reports whether p, on el, the tab button of t, is nearer the
// end of t's group than its start.
func (a *nativeApp) pastMiddle(el ui.Element, t *tab, p ui.Point) bool {
	r := el.Bounds()
	block := a.block(t)
	return float32(slices.Index(block, t))+(p.X-r.X)/r.W > float32(len(block))/2
}

// ungroup takes the pane of the tab id out of its group.
func (a *nativeApp) ungroup(id string) {
	if tree := a.tree(id); tree != nil {
		a.setTree(tree, tree.without(id))
	}
}

// showAlone dissolves the group of the tab id and shows it.
func (a *nativeApp) showAlone(id string) {
	if tree := a.tree(id); tree != nil {
		a.setTree(tree, nil)
	}
	a.show(id)
}

// placeBeside splits the pane of the tab beside and shows the tab id in the
// new half, leaving the pane it had.
func (a *nativeApp) placeBeside(beside, id string, vertical, before bool) {
	if beside == id || a.tab(beside) == nil {
		a.show(id)
		return
	}
	a.ungroup(id)
	old := a.tree(beside)
	tree := old
	if tree == nil {
		tree = &paneNode{id: beside}
	}
	a.setTree(old, tree.splitAt(beside, id, vertical, before))
	a.show(id)
}

// splitView lays out the panes of n.
func (a *nativeApp) splitView(n *paneNode) {
	if n.first == nil {
		if t := a.tab(n.id); t != nil {
			a.pane(t)
		}
		return
	}
	ui.Watch(n.ratio.Get, func(ratio, _ float32) {
		if ratio < 20 {
			n.ratio.Set(20)
		} else if ratio > 80 {
			n.ratio.Set(80)
		}
	})
	first := func() { a.splitView(n.first) }
	second := func() { a.splitView(n.second) }
	var split *ui.SplitElement
	if n.vertical {
		split = ui.SplitVerticalPercent(n.ratio, first, second)
	} else {
		split = ui.SplitPercent(n.ratio, first, second)
	}
	split.Gap(8).Reset(50).Style(fillStyle)
}

// dropSide is the edge of r nearest to at, relative to the size of r:
// vertical for the top or bottom one, before for the top or left one.
func dropSide(r ui.Rect, at ui.Point) (vertical, before bool) {
	x, y := (at.X-r.X)/r.W, (at.Y-r.Y)/r.H
	if min(y, 1-y) < min(x, 1-x) {
		return true, y < 0.5
	}
	return false, x < 0.5
}

// inMiddle reports whether at is in the central half of r, both ways.
func inMiddle(r ui.Rect, at ui.Point) bool {
	x, y := (at.X-r.X)/r.W, (at.Y-r.Y)/r.H
	return x >= 0.25 && x <= 0.75 && y >= 0.25 && y <= 0.75
}

// swaps reports whether the tab id dropped at p on el, the pane of t, swaps
// their panes: the middle does, for a tab of the same group.
func (a *nativeApp) swaps(el ui.Element, t *tab, id string, p ui.Point) bool {
	tree := a.tree(t.id)
	return tree != nil && tree.has(id) && inMiddle(el.Bounds(), p)
}

// dropPane makes el, the pane of t, take a dragged tab beside it or in its
// place, and shows what the tab would take.
func (a *nativeApp) dropPane(el ui.Element, t *tab) {
	type spot struct{ shown, swap, vertical, before bool }
	var at spot
	mark := func(next spot) {
		if next != at {
			at = next
			el.Repaint()
		}
	}
	el.OnDragMove(func(d *draggedTab, p ui.Point) {
		if d.t.id == t.id {
			return
		}
		vertical, before := dropSide(el.Bounds(), p)
		mark(spot{true, a.swaps(el, t, d.t.id, p), vertical, before})
	}).OnDragOver(func(_ *draggedTab, over bool) {
		if !over {
			mark(spot{})
		}
	}).OnDrop(func(d *draggedTab, p ui.Point) {
		d.to, d.beside = a, t.id
		d.vertical, d.before = dropSide(el.Bounds(), p)
		d.swap = a.swaps(el, t, d.t.id, p)
	}).DrawOver(func(p *ui.Painter, r ui.Rect) {
		if !at.shown {
			return
		}
		switch {
		case at.swap: // all of it
		case at.vertical:
			r.H /= 2
			if !at.before {
				r.Y += r.H
			}
		default:
			r.W /= 2
			if !at.before {
				r.X += r.W
			}
		}
		p.Fill(r, s.Palette.Accent.Alpha(0.3), 10)
	})
}

// The layout glyphs are drawn in whole DIPs, so that they are crisp: a
// rounded frame one DIP thick, and inside it a line at each split.

// glyphPart is the least a split leaves on either side of its line in the
// glyph; a part too small for that stays whole.
const glyphPart = 3

// layoutGlyph returns the lines of n in a frame of w by h, and the pane of
// active inside it, empty when n is nil: one pane is a plain frame.
func layoutGlyph(n *paneNode, active string, w, h int) (lines []image.Rectangle, fill image.Rectangle) {
	var walk func(n *paneNode, r image.Rectangle)
	walk = func(n *paneNode, r image.Rectangle) {
		if n.first != nil {
			size := r.Dx()
			if n.vertical {
				size = r.Dy()
			}
			at := int(float32(size-1)*n.ratio.Get()/100 + 0.5)
			if at >= glyphPart && size-1-at >= glyphPart {
				first, line, second := r, r, r
				if n.vertical {
					first.Max.Y, line.Min.Y = r.Min.Y+at, r.Min.Y+at
					line.Max.Y, second.Min.Y = line.Min.Y+1, line.Min.Y+1
				} else {
					first.Max.X, line.Min.X = r.Min.X+at, r.Min.X+at
					line.Max.X, second.Min.X = line.Min.X+1, line.Min.X+1
				}
				lines = append(lines, line)
				walk(n.first, first)
				walk(n.second, second)
				return
			}
		}
		if n.has(active) {
			fill = r
		}
	}
	if n != nil {
		walk(n, image.Rect(1, 1, w-1, h-1))
	}
	return lines, fill
}

// glyphSVG draws a frame of w by h with lines and fill in the text color.
func glyphSVG(w, h int, lines []image.Rectangle, fill image.Rectangle) *ui.SVG {
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" width="%d" height="%d" viewBox="0 0 %d %d" fill="currentColor">`+
		`<rect x=".5" y=".5" width="%d" height="%d" rx="2.5" fill="none" stroke="currentColor"/>`, w, h, w, h, w-1, h-1)
	rect := func(r image.Rectangle, opacity float32) {
		if !r.Empty() {
			fmt.Fprintf(&b, `<rect x="%d" y="%d" width="%d" height="%d" fill-opacity="%g"/>`, r.Min.X, r.Min.Y, r.Dx(), r.Dy(), opacity)
		}
	}
	rect(fill, 0.4)
	for _, line := range lines {
		rect(line, 1)
	}
	b.WriteString(`</svg>`)
	return ui.MustParseSVG([]byte(b.String()))
}

// The icons of the layout menu items, in the app's menu and those in the window.
var (
	sideBySideIcon   = layoutMenuIcon(image.Rect(7, 1, 8, 15))
	topAndBottomIcon = layoutMenuIcon(image.Rect(1, 7, 15, 8))
	onePaneIcon      = layoutMenuIcon()
)

func layoutMenuIcon(lines ...image.Rectangle) *mygo.MenuIcon {
	icon, err := mygo.NewMenuIconSVG(glyphSVG(16, 16, lines, image.Rectangle{}), true)
	if err != nil { // only for an SVG without a size
		panic(err)
	}
	return icon
}

// layoutButton is the header's Layout button, drawn as the window is split.
func (a *nativeApp) layoutButton() {
	ui.ButtonBase().Label(i18n.T("Layout")).Tooltip(func() string {
		if tree := a.shownTree(); tree != nil {
			return i18n.N("Split and layout (%d pane)", "Split and layout (%d panes)", tree.count())
		}
		return i18n.T("Split and layout")
	}).Style(iconButton).Menu(func(m *ui.Menu) {
		if t := a.target(); t != nil {
			a.layoutItems(m, t)
		}
	}).Children(func() {
		ui.Icon(func() *ui.SVG {
			lines, fill := layoutGlyph(a.shownTree(), a.keyboardID(), 18, 16)
			return glyphSVG(18, 16, lines, fill)
		}).Style(s.Width(18), s.Height(16), s.NoShrink(true))
	})
}

package native

import (
	"bytes"
	"cmp"
	"errors"
	"fmt"
	"image/png"
	"io/fs"
	"os"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	kalium5250 "github.com/kaliumsoft/Kalium5250"
	"golang.org/x/text/encoding/charmap"

	"kaliumterm/i18n"
	"kaliumterm/internal/vt5250"
	"kaliumterm/storage"
)

// pickScreenSave shows the system's save dialog, and blocks.
var pickScreenSave = func(parent *mygo.Window, title, name string) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: title, DefaultPath: name})
}

var (
	endedReason     = i18n.K("The session has ended; reconnect to use the screen")
	noSelection     = i18n.K("Drag over the screen to select a rectangle first")
	noDoubleByteMap = i18n.K("The hex map covers single-byte code pages only")
)

// windowOf is the window that holds t now: it may have moved.
func (a *nativeApp) windowOf(t *tab) *nativeApp {
	for _, b := range a.group.windows {
		if slices.Contains(b.tabs.Peek(), t) {
			return b
		}
	}
	return a
}

func (a *nativeApp) screenEvent(t *tab, midrange *vt5250.Terminal, event vt5250.Event) {
	a = a.windowOf(t)
	if event.URL == "" {
		a.screenAction(t, midrange, event.Action)
		return
	}
	if c := a.ctx.Load(); c != nil && t.prefs.OpenLinks && safeHostURL(event.URL) {
		c.OpenURL(event.URL)
	}
}

// safeHostURL reports whether an address a host shows may be opened with the
// system: only web and e-mail addresses, never a file or another scheme.
func safeHostURL(link string) bool {
	if address, ok := strings.CutPrefix(link, "mailto:"); ok {
		return strings.Contains(address, "@") && !strings.ContainsAny(address, `?&#/\ `)
	}
	return !keepNonWebLink(link)
}

// screenAction does the 5250 actions that are the app's.
func (a *nativeApp) screenAction(t *tab, midrange *vt5250.Terminal, name string) {
	sc := midrange.Snapshot()
	switch name {
	case "display-messages":
		if reason := midrange.MessagesBlocked(); reason != "" {
			a.report(errors.New(i18n.T("Display messages: %s", reason)))
		}
	case "copy-screen":
		a.copyText(vt5250.AreaText(sc, vt5250.WholeScreen(sc)))
	case "copy-selection", "sum-area":
		area, ok := midrange.Selected()
		if !ok {
			a.report(errors.New(i18n.T(noSelection)))
			return
		}
		text := vt5250.AreaText(sc, area)
		if name == "copy-selection" {
			a.copyText(text)
			return
		}
		view := a.w.View()
		total, count, skipped := vt5250.Sum(text, view.Decimal, view.Group)
		a.ask(&confirmRequest{title: i18n.T("Sum of the selected area"), ok: i18n.T("Copy total"), cancel: i18n.T("Close"),
			message: i18n.T("Total: %s\nNumbers added: %d. Other words skipped: %d.", total, count, skipped),
			onOK:    func() { a.copyText(total) }})
	case "save-text":
		a.saveScreen(i18n.T("Save screen as text"), "screen.txt", func() ([]byte, error) {
			return []byte(vt5250.AreaText(sc, vt5250.WholeScreen(sc)) + "\n"), nil
		})
	case "save-png":
		a.saveScreen(i18n.T("Save screen as PNG image"), "screen.png", func() ([]byte, error) { return screenPNG(sc) })
	case "print-pdf":
		a.saveScreen(i18n.T("Print screen to PDF"), "screen.pdf", func() ([]byte, error) { return screenPDF(sc), nil })
	case "hex-map":
		if midrange.DBCS {
			a.report(errors.New(i18n.T(noDoubleByteMap)))
			return
		}
		a.hexMap.Set(t)
	case "toggle-hotspots":
		a.toggleView(func(v *vt5250.View) { v.NoHotspots = !v.NoHotspots })
	case "toggle-ruler":
		a.toggleView(func(v *vt5250.View) { v.Ruler = !v.Ruler })
	case "toggle-crosshair":
		a.toggleView(func(v *vt5250.View) { v.Crosshair = !v.Crosshair })
	case "toggle-separators":
		a.toggleView(func(v *vt5250.View) { v.Separators = !v.Separators })
	}
}

func (a *nativeApp) copyText(text string) {
	if c := a.ctx.Load(); c != nil {
		c.WriteClipboard(text)
	}
}

func (a *nativeApp) toggleView(edit func(*vt5250.View)) {
	a.saveMidrange(func() error {
		err := a.w.editView(edit)
		if err != nil {
			a.report(err) // the settings window may be closed
		}
		return err
	})
}

// redraw5250 draws every 5250 screen again, after its View changed.
func (a *nativeApp) redraw5250() {
	for _, t := range a.group.tabs() {
		if midrange, ok := t.s.input.(*vt5250.Terminal); ok {
			midrange.Redraw()
		}
	}
}

// saveScreen saves what content makes, and reports only a failure.
func (a *nativeApp) saveScreen(title, name string, content func() ([]byte, error)) {
	saveAs(a.win, title, name, content, func(_ string, err error) {
		if err != nil {
			a.update(func() { a.report(fmt.Errorf("%s: %w", strings.ToLower(title[:1])+title[1:], err)) })
		}
	}, func(path string, replace func() error) {
		a.update(func() {
			a.ask(&confirmRequest{title: i18n.T("Replace the file?"), message: i18n.T("%s exists. Its content is lost.", path),
				ok: i18n.T("Replace"), destructive: true, onOK: func() {
					go func() {
						if err := replace(); err != nil {
							a.update(func() { a.report(err) })
						}
					}()
				}})
		})
	})
}

// saveAs asks where to save what content makes, then reports how that went. A
// file that is there is replaced only if ask calls replace. Both callbacks run
// off the UI thread.
func saveAs(parent *mygo.Window, title, name string, content func() ([]byte, error),
	report func(path string, err error), ask func(path string, replace func() error)) {
	go func() {
		path, err := pickScreenSave(parent, title, name)
		if err == nil && path == "" {
			return
		}
		var data []byte
		if err == nil {
			data, err = content()
		}
		if err == nil {
			err = writeNewFile(path, data)
		}
		if !errors.Is(err, fs.ErrExist) {
			report(path, err)
			return
		}
		ask(path, func() error { return storage.ReplacePrivateFile(path, data) })
	}()
}

// writeNewFile writes a file that only the user reads, and never over one.
func writeNewFile(path string, data []byte) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = file.Write(data)
	return errors.Join(err, file.Close())
}

var screenColors = [...]s.Color{
	kalium5250.ColorGreen: s.Hex("#55ff55"), kalium5250.ColorWhite: s.Hex("#ffffff"), kalium5250.ColorRed: s.Hex("#ff5555"),
	kalium5250.ColorBlue: s.Hex("#7b7bff"), kalium5250.ColorPink: s.Hex("#ff55ff"), kalium5250.ColorTurquoise: s.Hex("#55ffff"),
	kalium5250.ColorYellow: s.Hex("#ffff55"),
}

// screenPNG draws the screen with the system's fonts.
func screenPNG(sc kalium5250.Screen) ([]byte, error) {
	const cellW, cellH, margin = 10, 20, 8
	font := s.Of(s.Font("monospace"), s.FontSize(16))
	black := s.Hex("#000000")
	img := ui.RenderDraw(sc.Cols*cellW+2*margin, sc.Rows*cellH+2*margin, 2, func(p *ui.Painter, r ui.Rect) {
		p.Fill(r, black, 0)
		for row := range sc.Rows {
			for col := range sc.Cols {
				c := sc.At(row, col)
				if c.Attribute || c.Hidden || c.DBCS == kalium5250.DBCSTrail {
					continue
				}
				x, y, width := float32(margin+col*cellW), float32(margin+row*cellH), float32(cellW)
				if c.DBCS == kalium5250.DBCSLead {
					width *= 2
				}
				color := screenColors[c.Color]
				if c.Reverse {
					p.Fill(ui.Rect{X: x, Y: y, W: width, H: cellH}, color, 0)
					color = black
				}
				if c.Underline {
					p.Fill(ui.Rect{X: x, Y: y + cellH - 2, W: width, H: 1}, color, 0)
				}
				if c.Rune != ' ' && unicode.IsPrint(c.Rune) {
					p.Text(p.ShapeText(string(c.Rune), font, 0), x, y, color)
				}
			}
		}
	})
	var out bytes.Buffer
	err := png.Encode(&out, img)
	return out.Bytes(), err
}

// screenPDF is one A4 landscape page of the screen's text in Courier. The app
// and MyGo cannot print a native window, so printing goes through a PDF.
// shortcut: the standard font has Western European characters only; others
// print as "?". Embed a font to print more.
func screenPDF(sc kalium5250.Screen) []byte {
	return textPDF([][]string{strings.Split(vt5250.AreaText(sc, vt5250.WholeScreen(sc)), "\n")}, sc.Cols, sc.Rows)
}

// textPDF sets each page's lines in Courier on A4 landscape, small enough for
// cols columns and rows lines.
func textPDF(pages [][]string, cols, rows int) []byte {
	size := min(11, 782/(0.6*float64(max(cols, 1))), 535/(1.2*float64(max(rows, 1))))
	// Objects 1 to 3 are the catalog, the page list and the font; each page
	// and its content follow.
	objects := []string{"<< /Type /Catalog /Pages 2 0 R >>", "",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Courier /Encoding /WinAnsiEncoding >>"}
	var kids []string
	for _, lines := range pages {
		var page bytes.Buffer
		fmt.Fprintf(&page, "BT /F1 %.2f Tf %.2f TL 30 %.2f Td\n", size, size*1.2, 565-size)
		for _, line := range lines {
			page.WriteByte('(')
			for _, r := range line {
				b, ok := charmap.Windows1252.EncodeRune(r)
				if !ok {
					b = '?'
				}
				if b == '(' || b == ')' || b == '\\' {
					page.WriteByte('\\')
				}
				page.WriteByte(b)
			}
			page.WriteString(") Tj T*\n")
		}
		page.WriteString("ET\n")
		kids = append(kids, fmt.Sprintf("%d 0 R", len(objects)+1))
		objects = append(objects,
			fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 842 595] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", len(objects)+2),
			fmt.Sprintf("<< /Length %d >>\nstream\n%sendstream", page.Len(), page.String()))
	}
	objects[1] = fmt.Sprintf("<< /Type /Pages /Kids [%s] /Count %d >>", strings.Join(kids, " "), len(kids))
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	var offsets []int
	for i, object := range objects {
		offsets = append(offsets, out.Len())
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, object)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objects)+1)
	for _, offset := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", offset)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objects)+1, xref)
	return out.Bytes()
}

// screenMenu adds the Screen submenu of a 5250 session.
func (a *nativeApp) screenMenu(m *ui.Menu, t *tab, midrange *vt5250.Terminal) {
	m.Submenu(i18n.T("Screen"), func(m *ui.Menu) {
		ended := ""
		if t.closed.Peek() {
			ended = i18n.T(endedReason)
		}
		item := func(label, reason, action string) *ui.MenuItem {
			entry := m.Item(label).Disabled(reason != "").OnClick(func() { a.screenAction(t, midrange, action) })
			if reason != "" {
				entry.Tooltip(reason)
			}
			return entry
		}
		selected := ended
		if _, ok := midrange.Selected(); !ok && ended == "" {
			selected = i18n.T(noSelection)
		}
		item(i18n.T("Copy screen"), ended, "copy-screen")
		item(i18n.T("Copy selected area"), selected, "copy-selection")
		item(i18n.T("Sum selected area…"), selected, "sum-area")
		m.Separator()
		item(i18n.T("Save as text…"), ended, "save-text")
		item(i18n.T("Save as PNG image…"), ended, "save-png")
		item(i18n.T("Print to PDF…"), ended, "print-pdf")
		m.Separator()
		hex := ended
		if midrange.DBCS && ended == "" {
			hex = i18n.T(noDoubleByteMap)
		}
		item(i18n.T("Hex map…"), hex, "hex-map")
		messages := ended
		if messages == "" {
			messages = midrange.MessagesBlocked()
		}
		entry := m.Item(i18n.T("Display messages")).Disabled(messages != "").OnClick(func() {
			a.show(t.id)
			go midrange.Do("display-messages") // a send may block
		})
		if messages != "" {
			entry.Tooltip(messages)
		}
		m.Separator()
		view := a.w.View()
		item(i18n.T("Hotspots"), "", "toggle-hotspots").Checked(!view.NoHotspots)
		item(i18n.T("Ruler"), "", "toggle-ruler").Checked(view.Ruler)
		item(i18n.T("Crosshair"), "", "toggle-crosshair").Checked(view.Crosshair)
		item(i18n.T("Column separators"), "", "toggle-separators").Checked(view.Separators)
	})
}

// hexMapDialog shows the session's code page; a click types the character.
func (a *nativeApp) hexMapDialog() {
	ui.DialogFor(a.hexMap, func(t *tab, panel ui.Element) {
		panel.Label(i18n.T("Hex map")).Style(s.Width(600), s.Gap(4))
		midrange, ok := t.s.input.(*vt5250.Terminal)
		if !ok {
			return
		}
		ccsid := cmp.Or(midrange.CCSID, 37)
		page, err := vt5250.CodeTable(ccsid)
		if err != nil {
			ui.Text(err.Error()).Style(errorText)
			return
		}
		ui.Text(i18n.T("Hex map: CCSID %03d", ccsid)).Style(titleStyle)
		const digits = "0123456789ABCDEF"
		cell := s.Of(s.Width(32), s.Height(24), s.Padding(0), s.NoShrink(true))
		ui.Row().Style(s.Gap(2)).Children(func() {
			ui.Box().Style(cell)
			for _, d := range digits {
				ui.Text(string(d)).Style(cell, mutedText)
			}
		})
		for high := 4; high < 16; high++ {
			ui.Row().Style(s.Gap(2)).Children(func() {
				ui.Text(string(digits[high])+"x").Style(cell, mutedText)
				for low := range 16 {
					code := byte(high<<4 | low)
					r := page[code]
					if !unicode.IsPrint(r) || r == utf8.RuneError {
						ui.Box().Style(cell)
						continue
					}
					ui.Button(string(r)).Label(i18n.T("Type %c, hex %02X", r, code)).Tooltip(i18n.T("Hex %02X, U+%04X", code, r)).
						Style(cell).Disabled(t.closed).OnClick(func() {
						a.hexMap.Set(nil)
						a.show(t.id)
						go midrange.TypeChar(r)
					})
				}
			})
		}
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Close")).OnClick(func() { a.hexMap.Set(nil) })
		})
	})
}

var groupNames = map[string]string{"none": i18n.K("None"), ".": i18n.K("Point (.)"), ",": i18n.K("Comma (,)"), " ": i18n.K("Space"), "'": i18n.K("Apostrophe (')")}

// screenSettings are the 5250 screen, mouse, sum and keypad settings.
func (a *nativeApp) screenSettings(view vt5250.View) {
	save := func(edit func(*vt5250.View)) {
		a.saveMidrange(func() error { return a.w.editView(edit) })
	}
	toggle := func(title, description string, on bool, set func(*vt5250.View, bool)) {
		value := ui.NewSignal(on)
		ui.Watch(value.Get, func(v, _ bool) {
			if v != on {
				save(func(view *vt5250.View) { set(view, v) })
			}
		})
		settingSwitch(title, description, value)
	}
	settingsHeading(i18n.T("5250 screen and mouse"))
	toggle(i18n.T("Hotspots"), i18n.T("Click a web or e-mail address, or a function key legend such as F3=Exit."), !view.NoHotspots,
		func(v *vt5250.View, on bool) { v.NoHotspots = !on })
	toggle(i18n.T("Ruler"), i18n.T("Underline the cursor's row."), view.Ruler, func(v *vt5250.View, on bool) { v.Ruler = on })
	toggle(i18n.T("Crosshair"), i18n.T("Shade the cursor's row and column."), view.Crosshair, func(v *vt5250.View, on bool) { v.Crosshair = on })
	toggle(i18n.T("Column separators"), i18n.T("Show a dot in blank column separator positions."), view.Separators,
		func(v *vt5250.View, on bool) { v.Separators = on })
	toggle(i18n.T("Double click sends Enter"), "", !view.NoDoubleClick, func(v *vt5250.View, on bool) { v.NoDoubleClick = !on })
	toggle(i18n.T("Wheel rolls pages"), i18n.T("Send Roll Up and Roll Down."), !view.NoWheel, func(v *vt5250.View, on bool) { v.NoWheel = !on })
	choice := func(title, current string, options []string, set func(*vt5250.View, string)) {
		value := ui.NewSignal(current)
		ui.Watch(value.Get, func(v, _ string) {
			if v != current {
				save(func(view *vt5250.View) { set(view, v) })
			}
		})
		settingRow(title, i18n.T("Of the numbers Sum selected area adds."), func() {
			ui.SelectNamed(value, options, func(v string) string { return i18n.T(groupNames[v]) }).Label(title)
		})
	}
	decimal, group := view.Decimal, view.Group
	if decimal == "" {
		decimal = "."
	}
	if group == "" {
		group = "none"
	}
	choice(i18n.T("Decimal separator"), decimal, []string{".", ","}, func(v *vt5250.View, value string) {
		v.Decimal = value
		if v.Group == value {
			v.Group = ""
		}
	})
	choice(i18n.T("Grouping separator"), group, []string{"none", ".", ",", " ", "'"}, func(v *vt5250.View, value string) {
		v.Group = strings.TrimPrefix(value, "none")
	})
	settingsHeading(i18n.T("5250 keypad buttons"))
	ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
		for _, row := range midrangeKeys {
			for _, key := range row {
				shown := !slices.Contains(view.HiddenKeys, key.action)
				value := ui.NewSignal(shown)
				ui.Checkbox(value, key.label).OnChange(func() {
					on := value.Peek()
					save(func(v *vt5250.View) {
						v.HiddenKeys = slices.DeleteFunc(v.HiddenKeys, func(name string) bool { return name == key.action })
						if !on {
							v.HiddenKeys = append(v.HiddenKeys, key.action)
						}
					})
				})
			}
		}
	})
}

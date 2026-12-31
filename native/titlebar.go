package native

import (
	"runtime"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// The windows draw their own title bar, as Termius's do: the header drags
// the window, and on Linux and Windows KaliumTerm's own buttons minimize,
// maximize and close it. macOS keeps its traffic lights, which the header
// keeps clear of.

// ownWindowButtons reports whether KaliumTerm draws the window buttons.
var ownWindowButtons = runtime.GOOS != "darwin"

// framed returns the options with the system title bar hidden.
func framed(options mygo.WindowOptions) mygo.WindowOptions {
	options.TitleBarStyle = mygo.TitleBarHidden
	options.HideWindowButtons = ownWindowButtons
	return options
}

// windowFrame is a window as its title bar sees it: the window, once made,
// and whether it is maximized.
type windowFrame struct {
	window    func() *mygo.Window
	maximized *ui.Signal[bool]
}

func newWindowFrame(window func() *mygo.Window) *windowFrame {
	return &windowFrame{window: window, maximized: ui.NewSignal(false)}
}

// track gives the window the app icon and follows its maximized state, for
// the maximize button.
func (f *windowFrame) track(w *mygo.Window) {
	_ = w.SetIcon(appIcon) // a missing title bar or taskbar icon is not worth failing over
	w.OnResize(func() {
		maximized := w.IsMaximized()
		w.Update(func() { f.maximized.Set(maximized) })
	})
}

func (f *windowFrame) do(action func(*mygo.Window)) func() {
	return func() {
		if w := f.window(); w != nil {
			action(w)
		}
	}
}

// titleBar is a title bar: a row that drags the window, holding what fn
// makes, then the window buttons. A double click on its empty space runs
// doubleClick, when given, instead of maximizing the window.
func (f *windowFrame) titleBar(fn func(), doubleClick ...func()) {
	bar := ui.Current().TitleBar()
	row := ui.Row().DragWindow().Style(titleBarStyle, s.Dynamic(func() s.Attr {
		// Room for the traffic lights on macOS; zero elsewhere.
		return s.PaddingLeft(10 + bar.Get().Left)
	})).Children(func() {
		fn() // which ends with a Spacer or a growing element, for the window buttons to end the bar
		if ownWindowButtons {
			f.windowButtons()
		}
	})
	if len(doubleClick) > 0 {
		row.OnWindowDoubleClick(doubleClick[0])
	}
}

// Segoe Fluent Icons (Windows 11) and Segoe MDL2 Assets (Windows 10) have
// the system's window glyphs; elsewhere text stands in for them.
var windowGlyphs = func() (font, minimize, maximize, restore, close string) {
	if runtime.GOOS == "windows" {
		return "Segoe Fluent Icons, Segoe MDL2 Assets", "", "", "", ""
	}
	return "", "—", "☐", "❐", "✕"
}

func (f *windowFrame) windowButtons() {
	font, minimize, maximize, restore, closeGlyph := windowGlyphs()
	glyph := func(text any) {
		switch t := text.(type) {
		case string:
			ui.Text(t).Style(windowGlyph, s.When(font != "", s.Font(font)))
		case func() string:
			ui.Text(t).Style(windowGlyph, s.When(font != "", s.Font(font)))
		}
	}
	ui.Row().Style(windowButtonsStyle).Children(func() {
		ui.ButtonBase().Label(i18n.T("Minimize")).Tooltip(i18n.T("Minimize")).Style(windowButton).
			OnClick(f.do((*mygo.Window).Minimize)).Children(func() { glyph(minimize) })
		ui.ButtonBase().Label(func() string {
			if f.maximized.Get() {
				return i18n.T("Restore")
			}
			return i18n.T("Maximize")
		}).Style(windowButton).OnClick(f.do((*mygo.Window).ToggleMaximize)).Children(func() {
			glyph(func() string {
				if f.maximized.Get() {
					return restore
				}
				return maximize
			})
		})
		ui.ButtonBase().Label(i18n.T("Close window")).Tooltip(i18n.T("Close")).Style(windowButton, windowClose).
			OnClick(f.do((*mygo.Window).Close)).Children(func() { glyph(closeGlyph) })
	})
}

var (
	titleBarStyle = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Height(46), s.NoShrink(true),
		s.Background(s.Palette.Background))
	windowButtonsStyle = s.Of(s.Direction(s.Horizontal), s.Height(s.Fill), s.Align(s.Start), s.NoShrink(true), s.MarginLeft(4))
	windowButton       = s.Of(s.Width(46), s.Height(32), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.TextColor(s.Palette.Text), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Pressed(s.Background(s.Palette.SurfacePressed)))
	windowClose = s.Of(s.Hover(s.Background(s.Hex("#c42b1c")), s.TextColor(s.Hex("#ffffff"))),
		s.Pressed(s.Background(s.Hex("#b22a1b")), s.TextColor(s.Hex("#ffffff"))))
	windowGlyph = s.Of(s.FontSize(10), s.LineHeight(1))
)

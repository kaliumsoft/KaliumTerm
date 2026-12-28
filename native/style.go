package native

import (
	"io"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/shader"

	"kaliumterm/storage"
)

// terminalPalette is a terminal color scheme of the settings: its
// background, foreground and cursor, then the 16 colors of programs, in hex
// without the #.
type terminalPalette struct {
	Name, Background, Foreground, Cursor, ANSI string
}

// terminalPalettes are the color schemes in the order the settings show them.
var terminalPalettes = []terminalPalette{
	{"Default Dark", "17122b", "efe4fc", "c9a4f4", "343851 f24e50 008463 eca855 08639f c13282 2091f6 e2e3e8 8d91a5 ff7375 3ed7be fdc47d 6ba0c3 ff7dc5 44a7ff ffffff"},
	{"Default Light", "efe4fc", "17122b", "2233a6", "141729 f24e50 198c51 ab6918 004878 8f3c91 2091f6 eeeeee 3e4257 ff7375 21b568 fdc47d 1d6da2 ff7dc5 44a7ff ffffff"},
	{"Flexoki Dark", "100f0f", "cecdc3", "cecdc3", "100f0f af3029 66800b ad8301 205ea6 a02f6f 24837b 878580 6f6e69 d14d41 879a39 d0a215 4385be ce5d97 3aa99f cecdc3"},
	{"Kanagawa Wave", "1f1f28", "dcd7ba", "c8c093", "16161d c34043 5d864d c0a36e 7e9cd8 6f549b 6a9589 c8c093 727169 e9585b 98bb6c e6c384 7fb4ca a18bc4 8bc5b9 dcd7ba"},
	{"Hacker Blue", "010515", "11b7ff", "10b6ff", "1e2644 0d7eaf 529cbd 00608a 034765 648593 7ad6ff d1f1ff 2f385a 0fbdff 6fb7d3 43c3f4 5cc0e6 7ab2c7 4dceff fefefe"},
	{"Dracula", "282a36", "f8f8f2", "f8f8f2", "21222c ff5555 50fa7b f1fa8c bd93f9 ff79c6 8be9fd f8f8f2 6272a4 ff6e6e 69ff94 ffffa5 d6acff ff92df a4ffff ffffff"},
	{"Nord", "2e3440", "d8dee9", "d8dee9", "3b4252 bf616a a3be8c ebcb8b 81a1c1 b48ead 88c0d0 e5e9f0 4c566a bf616a a3be8c ebcb8b 81a1c1 b48ead 8fbcbb eceff4"},
	{"One Dark", "282c34", "abb2bf", "528bff", "282c34 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 abb2bf 5c6370 e06c75 98c379 e5c07b 61afef c678dd 56b6c2 ffffff"},
	{"Tokyo Night", "1a1b26", "c0caf5", "c0caf5", "15161e f7768e 9ece6a e0af68 7aa2f7 bb9af7 7dcfff a9b1d6 414868 f7768e 9ece6a e0af68 7aa2f7 bb9af7 7dcfff c0caf5"},
	{"Catppuccin Mocha", "1e1e2e", "cdd6f4", "f5e0dc", "45475a f38ba8 a6e3a1 f9e2af 89b4fa f5c2e7 94e2d5 bac2de 585b70 f38ba8 a6e3a1 f9e2af 89b4fa f5c2e7 94e2d5 a6adc8"},
	{"Gruvbox Dark", "282828", "ebdbb2", "ebdbb2", "282828 cc241d 98971a d79921 458588 b16286 689d6a a89984 928374 fb4934 b8bb26 fabd2f 83a598 d3869b 8ec07c ebdbb2"},
	{"Monokai", "272822", "f8f8f2", "f8f8f0", "272822 f92672 a6e22e f4bf75 66d9ef ae81ff a1efe4 f8f8f2 75715e f92672 a6e22e f4bf75 66d9ef ae81ff a1efe4 f9f8f5"},
	{"Solarized Dark", "002b36", "839496", "93a1a1", "073642 dc322f 859900 b58900 268bd2 d33682 2aa198 eee8d5 002b36 cb4b16 586e75 657b83 839496 6c71c4 93a1a1 fdf6e3"},
	{"Solarized Light", "fdf6e3", "657b83", "586e75", "073642 dc322f 859900 b58900 268bd2 d33682 2aa198 eee8d5 002b36 cb4b16 586e75 657b83 839496 6c71c4 93a1a1 fdf6e3"},
	{"CRT Green", "041309", "77ff94", "baffc4", "12361e 88ef95 54dc72 b1ffa0 41ba69 74d888 75f5aa 94fca4 398853 a4ffab 74ff87 d7ffc1 6be69c 96f8ad 9dffcd e2ffe6"},
	{"CRT DOS", "0000aa", "aaaaaa", "aaaaaa", "000000 aa0000 00aa00 aa5500 0000aa aa00aa 00aaaa aaaaaa 555555 ff5555 55ff55 ffff55 5555ff ff55ff 55ffff ffffff"},
	{"CRT Amber", "190e03", "ffbc55", "ffdf95", "462706 ff9442 eead45 ffce65 d38e39 ed994f ffb970 ffc578 a86b28 ffb668 ffc35b ffe092 ffad53 ffc181 ffd696 fff0c0"},
}

// Sample the rendered pane for phosphor bloom. Curve the scanlines and
// reflections only, keeping glyphs on their original mouse targets.
var crtGlass = sync.OnceValue(func() *shader.Shader {
	return shader.MustCompile(`package main
var Tint vec3
var Sweep float
var Time float

func Fragment(dst vec4, pos vec2) vec4 {
 size := rectSize()
 uv := pos / size
 q := uv*2-1
 edge := dot(q,q)
 base := backdropAt(pos).rgb
 halo := backdropSample(clamp(pos+vec2(1.5,0),vec2(0.5),size-0.5)).rgb
 halo += backdropSample(clamp(pos-vec2(1.5,0),vec2(0.5),size-0.5)).rgb
 halo += backdropSample(clamp(pos+vec2(0,1.5),vec2(0.5),size-0.5)).rgb
 halo += backdropSample(clamp(pos-vec2(0,1.5),vec2(0.5),size-0.5)).rgb
 light := dot(halo,vec3(0.299,0.587,0.114))*0.25
 scan := 0.94+0.09*cos((pos.y+q.x*q.x*q.y*2)*2.094395)
 band := 1-smoothstep(0,0.12,abs(uv.y-Sweep))
 glass := 1-0.30*smoothstep(0.55,2,edge)
 noise := fract(sin(dot(floor(pos),vec2(12.9898,78.233))+Time*43.0)*43758.5453)
 flicker := 1+0.02*sin(Time*6.0)
 phosphor := base + Tint*(0.024+light*0.42+band*0.025+noise*0.018)
 return vec4(min(vec3(1),phosphor*scan*glass*flicker),1)
}`)
})

// Paint above the terminal rows so selection and mouse coordinates stay unchanged.
func drawCRT(p *ui.Painter, r ui.Rect, scheme string) {
	var glow s.Color
	switch scheme {
	case "CRT Green":
		glow = s.RGBA(65, 255, 108, 0.055)
	case "CRT Amber":
		glow = s.RGBA(255, 157, 32, 0.065)
	case "CRT DOS":
		glow = s.RGBA(120, 120, 255, 0.06)
	default:
		return
	}
	if p.Accelerated() {
		sweep, now := float32(-1), float32(0)
		if !p.ReduceMotion() {
			const period = 8 * time.Second
			sweep = float32(p.Now().UnixNano()%int64(period))/float32(period)*1.3 - 0.15
			now = float32(p.Now().UnixNano()%int64(time.Hour)) / 1e9
			p.AnimationFrameRate(24)
		}
		paintCRTGlass(p, r, glow, sweep, now)
		return
	}
	p.FillRadialGradient(r, ui.RadialGradient{Stops: []ui.GradientStop{
		{Color: glow},
		{At: 0.62, Color: glow.Alpha(0)},
		{At: 0.86, Color: s.RGBA(0, 0, 0, 0.18)},
		{At: 1, Color: s.RGBA(0, 0, 0, 0.45)},
	}}, 0)
	// Dim rim approximates the curved glass edge without a shader.
	p.Fill(ui.Rect{X: r.X, Y: r.Y, W: r.W, H: 2}, s.RGBA(0, 0, 0, 0.35), 0)
	p.Fill(ui.Rect{X: r.X, Y: r.Y + r.H - 2, W: r.W, H: 2}, s.RGBA(0, 0, 0, 0.35), 0)
	for y := float32(2); y+1 <= r.H; y += 3 {
		p.Fill(ui.Rect{X: r.X, Y: r.Y + y, W: r.W, H: 1}, s.RGBA(0, 0, 0, 0.18), 0)
	}
}

func paintCRTGlass(p *ui.Painter, r ui.Rect, glow s.Color, sweep, now float32) {
	tint := [3]float32{float32(glow.R) / 255, float32(glow.G) / 255, float32(glow.B) / 255}
	crtGlass().Draw(p, r, shader.Options{Uniforms: map[string]any{"Tint": tint, "Sweep": sweep, "Time": now}})
}

// paletteNamed returns the color scheme of that name, or Default Dark.
func paletteNamed(name string) terminalPalette {
	for _, p := range terminalPalettes {
		if p.Name == name {
			return p
		}
	}
	return terminalPalettes[0]
}

// colors returns the palette's 16 program colors.
func (p terminalPalette) colors() []s.Color {
	var out []s.Color
	for _, c := range strings.Fields(p.ANSI) {
		out = append(out, s.Hex("#"+c))
	}
	return out
}

// terminalFonts follow the chosen font family, for the glyphs it lacks or
// when it is not installed.
const terminalFonts = "Consolas, Menlo, monospace"

// terminalPrefs are the settings a terminal shows with. Those that the
// terminal plugin changes only as it is made (the cursor, the scrollback,
// the secondary click and clipboard writes) remake the terminal when they change.
type terminalPrefs struct {
	FontFamily      string
	FontSize        float32
	LineHeight      float32
	Ligatures       bool
	Palette         string
	Cursor          string
	CursorBlink     bool
	Scrollback      uint
	CopyOnSelect    bool
	RightClickPaste bool
	OpenLinks       bool
	ClipboardWrite  bool
}

func terminalPrefsOf(settings storage.Settings) terminalPrefs {
	return terminalPrefs{
		FontFamily: settings.FontFamily, FontSize: settings.FontSize, LineHeight: settings.LineHeight, Ligatures: settings.Ligatures,
		Palette: settings.ColorScheme, Cursor: settings.Cursor,
		CursorBlink: settings.CursorBlink, Scrollback: settings.Scrollback,
		CopyOnSelect: settings.CopyOnSelect, RightClickPaste: settings.RightClickPaste,
		OpenLinks: settings.OpenLinks, ClipboardWrite: settings.ClipboardWrite,
	}
}

// madeWith reports whether a terminal made with p shows q without being
// made again.
func (p terminalPrefs) madeWith(q terminalPrefs) bool {
	return p.Cursor == q.Cursor && p.CursorBlink == q.CursorBlink && p.Scrollback == q.Scrollback && p.ClipboardWrite == q.ClipboardWrite &&
		p.RightClickPaste == q.RightClickPaste && (!p.RightClickPaste || p.CopyOnSelect == q.CopyOnSelect)
}

func (p terminalPrefs) font() terminal.Font {
	size := p.FontSize
	if size == 0 {
		size = 14
	}
	font := terminal.Font{Family: p.family(), Size: min(32, max(10, size)), LineHeight: min(2, max(1, p.LineHeight))}
	if !p.Ligatures {
		// Coding fonts make most of their ligatures with calt, the rest with liga.
		font.Features = []string{"-calt", "-liga"}
	}
	return font
}

// family is the font family list: the chosen family, then the defaults.
func (p terminalPrefs) family() string {
	if family := strings.TrimSpace(p.FontFamily); family != "" {
		return family + ", " + terminalFonts
	}
	return terminalFonts
}

func (p terminalPrefs) theme() *terminal.Theme {
	palette := paletteNamed(p.Palette)
	theme := &terminal.Theme{
		Background: s.Hex("#" + palette.Background),
		Foreground: s.Hex("#" + palette.Foreground),
		Cursor:     s.Hex("#" + palette.Cursor),
	}
	copy(theme.Palette[:], palette.colors())
	return theme
}

func (p terminalPrefs) cursor() terminal.CursorStyle {
	switch p.Cursor {
	case "Bar":
		return terminal.CursorBar
	case "Underline":
		return terminal.CursorUnderline
	}
	return terminal.CursorBlock
}

func (p terminalPrefs) copyOnSelect() terminal.CopyOnSelect {
	if p.CopyOnSelect {
		return terminal.CopyOnSelectClipboard
	}
	return terminal.CopyOnSelectNone
}

// scrollback converts lines of scrollback, as the settings count it (at most
// 100,000), to the bytes the terminal plugin keeps: about 160 a line.
func (p terminalPrefs) scrollback() int {
	if p.Scrollback == 0 {
		return -1
	}
	return int(min(p.Scrollback, 100_000)) * 160
}

// options returns the terminal options of p for a session connection.
func (p terminalPrefs) options(conn io.ReadWriteCloser) terminal.Options {
	options := terminal.Options{
		Conn:          conn,
		NoExitMessage: true,
		Font:          p.font(),
		Theme:         p.theme(),
		Cursor:        p.cursor(),
		NoBlink:       !p.CursorBlink,
		Scrollback:    p.scrollback(),
		CopyOnSelect:  p.copyOnSelect(),
		// Off by default: a remote program could put a command there to be pasted.
		NoClipboardWrite: !p.ClipboardWrite,
		Padding:          terminal.Padding{X: 8, Y: 6},
	}
	// A secondary click pastes. With copy on select the selection is already
	// copied, so it pastes over it, as PuTTY does; otherwise it copies a
	// selection first.
	switch {
	case p.RightClickPaste && p.CopyOnSelect:
		options.RightClick = terminal.RightClickPaste
	case p.RightClickPaste:
		options.RightClick = terminal.RightClickCopyOrPaste
	}
	return options
}

// keepNonWebLink tells the terminal's OpenLink that a Ctrl+click
// (Command+click on macOS) opens a link in the browser only when it is an
// http or https URL. It reports the others handled, so that a link a remote
// program prints, as a file: or ms-settings: one, opens nothing with the
// system. A file path or file: link may still be
// offered for download.
func keepNonWebLink(link string) bool {
	u, err := url.Parse(link)
	return err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == ""
}

// applyChrome gives a window the interface theme of the settings: dark,
// light, or the system's appearance.
func (a *nativeApp) applyChrome(c *ui.Context) {
	type mode struct{ light, system bool }
	ui.Watch(func() mode {
		settings := a.data.Get().Settings
		return mode{settings.LightUI, settings.UIFollowSystem}
	}, func(m, _ mode) {
		if m.system {
			c.SetThemes(chromeTheme(true), chromeTheme(false))
		} else {
			c.SetTheme(chromeTheme(m.light))
		}
	})
}

// chromeTheme is the interface theme in the Kalium Software brand colors: ink,
// lilac, mist and cobalt. Lilac text only goes on ink, never on mist or white.
func chromeTheme(light bool) *ui.Theme {
	if light {
		t := *ui.LightTheme()
		t.Background = s.Hex("#efe4fc")
		t.Surface = s.Hex("#ffffff")
		t.SurfaceHover = s.Hex("#e0cdf7")
		t.SurfacePressed = s.Hex("#d6bef3")
		t.Border = s.Hex("#cdb9e6")
		t.BorderStrong = s.Hex("#7d739c")
		t.Text = s.Hex("#17122b")
		t.TextMuted = s.Hex("#544e6b")
		t.Accent = s.Hex("#2233a6")
		t.AccentHover = s.Hex("#1b2a8c")
		t.AccentPressed = s.Hex("#152170")
		t.InactiveAccent = s.Hex("#544e6b")
		t.Success = s.Hex("#128047")
		t.Danger = s.Hex("#b3261e")
		t.Scrollbar = s.Hex("#17122b").Alpha(0.32)
		t.Selection = s.Hex("#2233a6").Alpha(0.25)
		t.Focus = s.Hex("#2233a6")
		return &t
	}
	t := *ui.DarkTheme()
	t.Background = s.Hex("#17122b")
	t.Surface = s.Hex("#221b3d")
	t.SurfaceHover = s.Hex("#2b2348")
	t.SurfacePressed = s.Hex("#372d5a")
	t.Border = s.Hex("#453b66")
	t.BorderStrong = s.Hex("#8f86ad")
	t.Text = s.Hex("#efe4fc")
	t.TextMuted = s.Hex("#b8afd1")
	t.Accent = s.Hex("#c9a4f4")
	t.AccentHover = s.Hex("#d9bff8")
	t.AccentPressed = s.Hex("#b48ae6")
	t.AccentText = s.Hex("#17122b")
	t.InactiveAccent = s.Hex("#8f86ad")
	t.Danger = s.Hex("#ff7375")
	t.Scrollbar = s.Hex("#efe4fc").Alpha(0.35)
	t.Selection = s.Hex("#c9a4f4").Alpha(0.35)
	t.Focus = s.Hex("#c9a4f4")
	return &t
}

const headerLabelBottomPadding = 7

// Sizes tabstrip.go also places the tabs by.
const (
	tabWidth       = 180
	tabGap         = 2
	iconButtonSize = 30
	tabArrowWidth  = 24
	newTabMargin   = 4
)

var (
	fillStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill))
	chipStyle = s.Of(s.AlignSelf(s.End), s.Padding(5, 12, headerLabelBottomPadding, 12),
		s.Radius(8), s.Background(s.Palette.Surface), s.BorderWidth(0),
		s.TextColor(s.Palette.TextMuted), s.NoShrink(true), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
	iconButton = s.Of(s.AlignSelf(s.End), s.Width(iconButtonSize), s.Height(iconButtonSize), s.Radius(8),
		s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.TextColor(s.Palette.TextMuted), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover), s.TextColor(s.Palette.Text)))
	iconGlyph     = s.Of(s.FontSize(22), s.LineHeight(1))
	headerDivider = s.Of(s.Width(1), s.Height(20), s.Margin(0, 4), s.Background(s.Palette.Border), s.NoShrink(true))
	// Tabs as Tabby's: flat, the open ones lit with an accent line on top.
	tabStripStyle = s.Of(s.Direction(s.Horizontal), s.Align(s.End), s.Gap(tabGap), s.MinWidth(0), s.Height(s.Fill), s.Overflow(s.ScrollX))
	tabStyle      = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(7, 8, headerLabelBottomPadding, 12),
		s.Radius(8, 8, 0, 0), s.BorderWidth(2, 0, 0, 0), s.BorderColor(s.Color{}), s.TextColor(s.Palette.TextMuted),
		s.Cursor(s.CursorPointer), s.Width(tabWidth), s.MinWidth(110), s.Shrink(1), s.Hover(s.Background(s.Palette.SurfaceHover)))
	// The room for the tabs, their arrows and the + button: all the title
	// bar has left, however many tabs there are.
	tabBarStyle = s.Of(s.Direction(s.Horizontal), s.Align(s.End), s.Gap(tabGap), s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
	// An arrow's place, kept while the tabs overflow, so that the strip does
	// not move as the arrow comes and goes.
	tabArrowSlot   = s.Of(s.Width(tabArrowWidth), s.Height(s.Fill), s.Justify(s.End), s.NoShrink(true))
	tabArrowButton = s.Width(tabArrowWidth)
	tabMenuAnchor  = s.Of(s.Width(s.Fill), s.Height(0), s.Invisible(true))
	tabActive      = s.Of(s.Background(s.Palette.Surface), s.BorderColor(s.Palette.Accent), s.TextColor(s.Palette.Text))
	// The tabs of a split are one slab, rounded at its ends, with a faint
	// line along it, stronger while the split is on screen.
	groupFill        = s.Palette.TextMuted.Alpha(0.06) // fainter than the lit tab's surface
	groupLine        = s.Palette.TextMuted.Alpha(0.3)
	shownGroupLine   = s.Palette.TextMuted.Alpha(0.7)
	tabInGroup       = s.Of(s.Background(groupFill), s.BorderColor(groupLine), s.Hover(s.Background(s.Palette.SurfaceHover)))
	tabAfterAnother  = s.Of(s.Radius(0, 8, 0, 0))
	tabBeforeAnother = s.Of(s.Radius(8, 0, 0, 0))
	tabBetween       = s.Of(s.Radius(0))
	tabGrouped       = s.Of(s.BorderColor(shownGroupLine))
	statusDotStyle   = s.Of(s.Width(8), s.Height(8), s.Radius(4), s.NoShrink(true), s.Background(s.Palette.Success))
	tabTitle         = s.Of(s.SingleLine(true), s.MinWidth(0), s.Grow(1))
	tabClose         = s.Of(s.Width(18), s.Height(18), s.Radius(5), s.Align(s.Center), s.Justify(s.Center), s.NoShrink(true),
		s.Opacity(0), s.GroupHover(s.Opacity(1)), s.Hover(s.Background(s.Palette.SurfaceHover)), s.Cursor(s.CursorPointer))
	tabCloseShown = s.Opacity(1)
	noticeStyle   = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(8, 14),
		s.Background(s.Hex("#c9a4f4")), s.TextColor(s.Hex("#17122b")))
	workspaceStyle = s.Of(s.Grow(1), s.MinHeight(0), s.Padding(8))
	paneStyle      = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Radius(12), s.Overflow(s.Clip))
	paneFocused   = s.BorderColor(s.Palette.Accent)
	endedBarStyle = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(6, 8, 6, 14),
		s.Background(s.Palette.Surface), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
	paneTitle    = s.Of(s.FontWeight(s.Semibold), s.Grow(1), s.MinWidth(0), s.SingleLine(true))
	mutedText    = s.TextColor(s.Palette.TextMuted)
	terminalArea = s.Of(s.Grow(1), s.Width(s.Fill), s.MinHeight(0))
	commandRow   = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Padding(8), s.BorderWidth(1, 0, 0, 0), s.BorderColor(s.Palette.Border))
	emptyStyle   = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.Align(s.Center), s.Justify(s.Center), s.Gap(6))
	titleStyle   = s.Of(s.FontSize(18), s.FontWeight(s.Semibold))
	dialogWide   = s.Of(s.Width(760), s.MaxWidth(760), s.Gap(10))
	dialogMedium = s.Of(s.Width(560), s.MaxWidth(560), s.Gap(10))
	toolbarStyle = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Wrap(true), s.GapY(6))
	recordStyle  = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(6), s.Wrap(true), s.GapY(6), s.Padding(8, 0),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))
	recordText = s.Of(s.Grow(1), s.MinWidth(160), s.Gap(2))
	smallMuted = s.Of(s.FontSize(12), s.TextColor(s.Palette.TextMuted))
	errorText  = s.TextColor(s.Palette.Danger)
	buttonRow  = s.Of(s.Direction(s.Horizontal), s.Gap(8), s.Justify(s.End))
	fieldStyle = s.Of(s.Gap(4))
	listBox    = s.Of(s.MaxHeight(440), s.MinHeight(60))
)

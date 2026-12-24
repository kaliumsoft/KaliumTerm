package native

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestCRTScanlines(t *testing.T) {
	for _, name := range []string{"CRT Green", "CRT Amber", "CRT DOS", "Default Dark"} {
		palette := paletteNamed(name)
		tt := ui.NewTester(func() {
			ui.Box().Style(s.Width(100), s.Height(100), s.Background(s.Hex("#808080"))).
				DrawOver(func(p *ui.Painter, r ui.Rect) { drawCRT(p, r, palette.Name) })
		}, 100, 100)
		t.Cleanup(tt.Close)
		tt.Frame()
		img := tt.Image()
		line, gap := img.RGBAAt(50, 50), img.RGBAAt(50, 51)
		if (line.G < gap.G) != (name != "Default Dark") {
			t.Errorf("%s scanline %v, gap %v", name, line, gap)
		}
	}
}

func TestKeepNonWebLink(t *testing.T) {
	for link, kept := range map[string]bool{
		"https://example.com/a?b=c":            false,
		"http://localhost:8080":                false,
		"HTTPS://Example.com":                  false,
		"file:///C:/Windows/System32/calc.exe": true,
		"ms-settings:privacy":                  true,
		"javascript:alert(1)":                  true,
		"ssh://box.test":                       true,
		"https:no-host":                        true,
		"./README.md":                          true,
		"/etc/passwd":                          true,
	} {
		if got := keepNonWebLink(link); got != kept {
			t.Errorf("keepNonWebLink(%q) = %v, want %v", link, got, kept)
		}
	}
}

func TestCRTGlass(t *testing.T) {
	tt := ui.NewTester(func() {
		ui.Box().Style(s.Width(32), s.Height(32), s.Background(s.Hex("#000000"))).DrawOver(func(p *ui.Painter, r ui.Rect) {
			p.Fill(ui.Rect{X: 16, Y: 0, W: 1, H: 32}, s.Hex("#ffffff"), 0)
			paintCRTGlass(p, r, s.Hex("#40ff70"), -1, 0)
		})
	}, 32, 32)
	t.Cleanup(tt.Close)
	tt.Frame()
	img := tt.Image()
	halo, gap := img.RGBAAt(17, 16), img.RGBAAt(22, 16)
	if halo.G <= gap.G || halo.G <= halo.R {
		t.Fatalf("expected green halo, got %v vs %v", halo, gap)
	}
}

package main

import (
	"testing"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

func TestCRTScanlines(t *testing.T) {
	for _, name := range []string{"CRT Green", "CRT Amber", "Default Dark"} {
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

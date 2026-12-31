package native

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// A translated interface shows other names and keeps the same values.
func TestSpanishKeepsValues(t *testing.T) {
	i18n.Load(t.TempDir(), "es", nil)
	t.Cleanup(func() { i18n.Load(t.TempDir(), "en", nil) })
	a := newNativeApp(&workspace{}, errNoTerminal)
	tt := ui.NewTester(a.view, 1180, 760)
	defer tt.Close()
	a.openLibrary()
	tt.Frame()
	if !tt.HasText("Biblioteca") || !tt.HasText("Identidades") {
		t.Fatalf("library: %q", tt.Texts())
	}
	if err := tt.Click("Identidades"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if got := a.library.collection.Peek(); got != "Identities" || !tt.HasText("Agregar identidad") {
		t.Fatalf("section %q: %q", got, tt.Texts())
	}
}

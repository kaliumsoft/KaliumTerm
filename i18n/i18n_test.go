package i18n

import (
	"bytes"
	"encoding/json"
	"flag"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "write locales/en.json from the Go sources")

// sourceKeys are the literal texts given to i18n.T, N and K in the module.
func sourceKeys(t *testing.T) map[string]bool {
	t.Helper()
	keys := map[string]bool{}
	files := token.NewFileSet()
	err := filepath.WalkDir("..", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && path != ".." && strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if d.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		file, err := parser.ParseFile(files, path, nil, 0)
		if err != nil {
			return err
		}
		ast.Inspect(file, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			fun, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			if pkg, ok := fun.X.(*ast.Ident); !ok || pkg.Name != "i18n" {
				return true
			}
			texts := map[string]int{"T": 1, "K": 1, "N": 2, "Error": 1}[fun.Sel.Name]
			for _, arg := range call.Args[:texts] {
				if lit, ok := arg.(*ast.BasicLit); ok && lit.Kind == token.STRING {
					key, err := strconv.Unquote(lit.Value)
					if err != nil {
						t.Fatal(err)
					}
					keys[key] = true
				}
			}
			return true
		})
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return keys
}

func readCatalog(t *testing.T, name string) map[string]string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("locales", name))
	if err != nil {
		t.Fatal(err)
	}
	var messages map[string]string
	if err := json.Unmarshal(raw, &messages); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	return messages
}

// Every built-in language has each text of the sources, no other, and the
// same format verbs; en.json is the template for new ones. A regional one
// with a built-in base, such as es-ES, may have only the texts that differ.
func TestCatalogs(t *testing.T) {
	keys := sourceKeys(t)
	if *update {
		template := map[string]string{nameKey: "English (US)"}
		for key := range keys {
			template[key] = key
		}
		var out bytes.Buffer
		encoder := json.NewEncoder(&out)
		encoder.SetEscapeHTML(false)
		encoder.SetIndent("", "\t")
		if err := encoder.Encode(template); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join("locales", "en.json"), out.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	entries, err := os.ReadDir("locales")
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		messages := readCatalog(t, entry.Name())
		if messages[nameKey] == "" {
			t.Errorf("%s: no %s", entry.Name(), nameKey)
		}
		delete(messages, nameKey)
		variant := strings.Contains(entry.Name(), "-") // e.g. es-ES.json
		for _, key := range slices.Sorted(maps.Keys(keys)) {
			switch translated := messages[key]; {
			case translated == "" && !variant:
				t.Errorf("%s: missing %q", entry.Name(), key)
			case translated != "" && !maps.Equal(verbs(key), verbs(translated)):
				t.Errorf("%s: %q has other format verbs: %q", entry.Name(), key, translated)
			}
		}
		for key := range messages {
			if !keys[key] {
				t.Errorf("%s: unused %q", entry.Name(), key)
			}
		}
	}
}

// A regional language falls back to its base language, then English.
func TestVariants(t *testing.T) {
	t.Cleanup(func() { current.Store(nil) })
	dir := t.TempDir()
	for name, content := range map[string]string{
		"es.json":    `{"Cancel":"Anular","Add host":"Nuevo host"}`,
		"es-AR.json": `{"Connect":"Conectate"}`,
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for locale, want := range map[string]string{
		"es_ES.UTF-8": "es-ES", "es_MX.UTF-8": "es", "es_AR": "es-AR", "es": "es",
		"en_GB.UTF-8": "en-GB", "en_AU": "en-GB", "en_US.UTF-8": "en", "ca_ES@valencia": "en",
	} {
		if Load(dir, "", []string{locale}); Current() != want {
			t.Errorf("%s: %s, want %s", locale, Current(), want)
		}
	}
	// The user's es.json reaches es-ES where that has no text of its own.
	Load(dir, "es-ES", nil)
	if T("Cancel") != "Anular" || T("Add host") != "Añadir host" {
		t.Errorf("es-ES: %q, %q", T("Cancel"), T("Add host"))
	}
	Load(dir, "es-AR", nil)
	if T("Connect") != "Conectate" || T("Cancel") != "Anular" || T("Library") != "Biblioteca" {
		t.Errorf("es-AR: %q, %q, %q", T("Connect"), T("Cancel"), T("Library"))
	}
	Load(dir, "en-GB", nil)
	if T("Connect") != "Connect" {
		t.Errorf("en-GB: %q", T("Connect"))
	}
}

func TestLoad(t *testing.T) {
	t.Cleanup(func() { current.Store(nil) })
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("es.json", `{"Cancel":"Anular","Delete %s?":"Borrar %d","Close %s":"Cerrar"}`)
	write("de.json", `{"_name":"Deutsch","Cancel":"Abbrechen","%s (now in %s)":"%[2]s: %[1]s"}`)
	write("fr.json", `not json`)
	write("it.json", `{"Cancel":"`+strings.Repeat("a", maxUserFile)+`"}`)

	Load(dir, "", []string{"pt-BR", "es-MX"})
	if Current() != "es" || T("Cancel") != "Anular" || T("Connect") != "Conectar" {
		t.Fatalf("system default: %s, %q", Current(), T("Cancel"))
	}
	// Translations with other verbs keep the built-in one, or English.
	if got := T("Delete %s?", "x"); got != "¿Eliminar x?" {
		t.Errorf("bad verb: %q", got)
	}
	var codes []string
	for _, l := range Languages() {
		codes = append(codes, l.Code)
	}
	if !slices.Equal(codes, []string{"de", "en-GB", "en", "es-ES", "es"}) {
		t.Errorf("languages %v", codes)
	}

	Load(dir, "de", []string{"es"})
	if got := T("%s (now in %s)", "a", "b"); got != "b: a" || T("Connect") != "Connect" {
		t.Errorf("chosen: %q", got)
	}
	Load(dir, "xx", nil)
	if Current() != "en" || T("Cancel") != "Cancel" {
		t.Errorf("unknown: %s", Current())
	}
	if got := N("%d pane", "%d panes", 1) + ", " + N("%d pane", "%d panes", 2); got != "1 pane, 2 panes" {
		t.Errorf("plural: %q", got)
	}
}

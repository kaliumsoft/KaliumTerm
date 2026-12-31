// Package i18n translates the texts KaliumTerm shows. The English text is
// the key: a text without a translation shows in English. A regional language
// such as es-ES needs only the texts that differ from its base language's. See
// docs/TRANSLATING.md.
//
// Translate only what is displayed, never a value that is saved or compared.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
)

//go:generate go test -run TestCatalogs -update

//go:embed locales/*.json
var locales embed.FS

const (
	nameKey     = "_name" // the language's own name, in its file
	maxUserFile = 1 << 20
)

// Language is a language there are translations for.
type Language struct{ Code, Name string }

type state struct {
	code     string
	messages map[string]string
	list     []Language
}

var current atomic.Pointer[state]

// T returns english in the language loaded, formatted as fmt.Sprintf does
// when args are given.
func T(english string, args ...any) string {
	if s := current.Load(); s != nil {
		if translated, ok := s.messages[english]; ok {
			english = translated
		}
	}
	if len(args) == 0 {
		return english
	}
	return fmt.Sprintf(english, args...)
}

// N is T of one when n is 1, else of other. Without args, n is formatted;
// both texts must then have its verb.
// shortcut: two plural forms only; add rules per language when one needs more.
func N(one, other string, n int, args ...any) string {
	if len(args) == 0 {
		args = []any{n}
	}
	if n == 1 {
		return T(one, args...)
	}
	return T(other, args...)
}

// K marks a text that is translated later, where it is shown, with T. It
// returns english unchanged, so it can name a value.
func K(english string) string { return english }

// Error is an error for a package variable: its text is translated when it
// is shown, and errors.Is matches it as any other.
func Error(english string) error { return &textError{english} }

type textError struct{ english string }

func (e *textError) Error() string { return T(e.english) }

// Current is the code of the language loaded.
func Current() string {
	if s := current.Load(); s != nil {
		return s.code
	}
	return "en"
}

// Languages returns the languages there are, sorted by name.
func Languages() []Language {
	if s := current.Load(); s != nil {
		return slices.Clone(s.list)
	}
	return []Language{{"en", "English (US)"}}
}

// Load reads the built-in languages and those of the *.json files of dir,
// which add to or override them, and then shows choice, or, for "" or one
// there is none of, the first of preferred there is, else English.
func Load(dir, choice string, preferred []string) {
	catalogs := map[string]map[string]string{}
	entries, _ := locales.ReadDir("locales")
	for _, entry := range entries {
		raw, err := locales.ReadFile(path.Join("locales", entry.Name()))
		if err == nil {
			err = merge(catalogs, entry.Name(), raw)
		}
		if err != nil {
			log.Printf("language %s: %v", entry.Name(), err)
		}
	}
	files, _ := os.ReadDir(dir)
	for _, file := range files {
		if file.IsDir() || !strings.HasSuffix(file.Name(), ".json") {
			continue
		}
		raw, err := readLimited(filepath.Join(dir, file.Name()))
		if err == nil {
			err = merge(catalogs, file.Name(), raw)
		}
		if err != nil {
			log.Printf("language file %s ignored: %v", file.Name(), err)
		}
	}

	s := &state{code: "en"}
	for _, code := range slices.Sorted(maps.Keys(catalogs)) {
		s.list = append(s.list, Language{code, cmpName(catalogs[code][nameKey], code)})
	}
	slices.SortStableFunc(s.list, func(a, b Language) int { return strings.Compare(a.Name, b.Name) })
	for _, wanted := range append([]string{choice}, preferred...) {
		if code := match(catalogs, wanted); code != "" {
			s.code = code
			break
		}
	}
	// A regional language has its base language's texts where it has none.
	s.messages = map[string]string{}
	if base := match(catalogs, strings.Split(s.code, "-")[0]); base != s.code {
		maps.Copy(s.messages, catalogs[base])
	}
	maps.Copy(s.messages, catalogs[s.code])
	current.Store(s)
}

func cmpName(name, code string) string {
	if name == "" {
		return code
	}
	return name
}

// britishRegions write English as the United Kingdom does.
var britishRegions = []string{"IE", "AU", "NZ", "IN", "ZA"}

// match is the language of catalogs for a tag such as "es-MX" or the locale
// "es_MX.UTF-8": the tag itself, else its base language.
func match(catalogs map[string]map[string]string, tag string) string {
	tag, _, _ = strings.Cut(tag, ".")
	tag, _, _ = strings.Cut(tag, "@")
	tag = strings.ReplaceAll(tag, "_", "-")
	base, region, _ := strings.Cut(tag, "-")
	wanted := []string{tag}
	if strings.EqualFold(base, "en") && slices.Contains(britishRegions, strings.ToUpper(region)) {
		wanted = append(wanted, "en-GB")
	}
	for _, w := range append(wanted, base) {
		for code := range catalogs {
			if w != "" && strings.EqualFold(code, w) {
				return code
			}
		}
	}
	return ""
}

func readLimited(name string) ([]byte, error) {
	// Not a pipe or a device, which opening or reading could wait on.
	info, err := os.Stat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("not a regular file")
	}
	f, err := os.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxUserFile+1))
	if err == nil && len(raw) > maxUserFile {
		err = fmt.Errorf("larger than %d KiB", maxUserFile>>10)
	}
	return raw, err
}

var codePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// merge adds the translations of the file name to its language's. Those
// that are empty, or would break formatting, are left out.
func merge(catalogs map[string]map[string]string, name string, raw []byte) error {
	code := strings.ReplaceAll(strings.TrimSuffix(name, ".json"), "_", "-")
	if !codePattern.MatchString(code) {
		return fmt.Errorf("%q is not a language code", code)
	}
	var messages map[string]string
	if err := json.Unmarshal(raw, &messages); err != nil {
		return err
	}
	if existing := match(catalogs, code); strings.EqualFold(existing, code) {
		code = existing
	}
	if catalogs[code] == nil {
		catalogs[code] = map[string]string{}
	}
	for english, translated := range messages {
		if translated == "" {
			continue
		}
		if english != nameKey && !maps.Equal(verbs(english), verbs(translated)) {
			log.Printf("language %s: %q has other format verbs than its English", code, english)
			continue
		}
		catalogs[code][english] = translated
	}
	return nil
}

var verbPattern = regexp.MustCompile(`%[-+# 0]*(?:\[(\d+)\])?(\*|\d+)?(?:\.(?:\*|\d+)?)?(?:\[(\d+)\])?(.|$)`)

// verbs maps each argument a format takes to its verb, so that a
// translation may reorder them with %[2]s.
func verbs(format string) map[int]string {
	found := map[int]string{}
	arg := 1
	for _, m := range verbPattern.FindAllStringSubmatch(format, -1) {
		verb := m[4]
		if verb == "%" {
			continue
		}
		for _, index := range []string{m[1], m[3]} {
			if n, err := strconv.Atoi(index); err == nil {
				arg = n
			}
		}
		if m[2] == "*" {
			verb = "*" + verb
		}
		found[arg] += verb
		arg++
	}
	return found
}

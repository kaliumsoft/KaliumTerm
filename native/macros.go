package native

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"kaliumterm/i18n"
	"kaliumterm/internal/vt5250"
	"kaliumterm/storage"
)

// The 5250 macros and key bindings are kept beside the saved data, as the
// hosts' systems are.
const tn5250File = "tn5250.json"

const (
	maxTN5250File = 1 << 20
	maxMacros     = 100
	maxMacroName  = 64
	maxKeyChanges = 500
	noMacro       = "None" // the host editor's choice of no macro
)

// tn5250Saved is the content of tn5250File. Keys holds only what differs
// from vt5250.DefaultKeys; "" unbinds a key.
type tn5250Saved struct {
	Keys   map[string]string `json:"keys,omitempty"`
	Macros []vt5250.Macro    `json:"macros,omitempty"`
	View   vt5250.View       `json:"view,omitzero"`
}

func (s tn5250Saved) macro(name string) int {
	return slices.IndexFunc(s.Macros, func(m vt5250.Macro) bool { return m.Name == name })
}

func (s tn5250Saved) validate() error {
	if len(s.Macros) > maxMacros {
		return fmt.Errorf(i18n.T("there are more than %d macros"), maxMacros)
	}
	if !s.View.Valid() {
		return errors.New(i18n.T("the decimal and grouping separators must differ"))
	}
	if len(s.Keys) > maxKeyChanges {
		return errors.New(i18n.T("there are too many key bindings"))
	}
	for key, binding := range s.Keys {
		if binding != "" && !vt5250.KnownBinding(binding) {
			return fmt.Errorf(i18n.T("key %q has an unknown action %q"), key, binding)
		}
	}
	names := map[string]bool{}
	for _, m := range s.Macros {
		if err := checkMacroName(m.Name); err != nil {
			return err
		}
		if names[m.Name] {
			return fmt.Errorf(i18n.T("a macro named %q already exists"), m.Name)
		}
		names[m.Name] = true
		if len(m.Steps) > vt5250.MaxSteps || slices.ContainsFunc(m.Steps, func(s vt5250.Step) bool { return !s.Valid() }) {
			return fmt.Errorf(i18n.T("macro %q has too many or unknown steps"), m.Name)
		}
	}
	return nil
}

func checkMacroName(name string) error {
	switch {
	case name == "" || name != strings.TrimSpace(name):
		return errors.New(i18n.T("enter a name"))
	case utf8.RuneCountInString(name) > maxMacroName:
		return fmt.Errorf(i18n.T("the name is longer than %d characters"), maxMacroName)
	case strings.ContainsFunc(name, unicode.IsControl):
		return errors.New(i18n.T("the name has control characters"))
	case name == noMacro:
		return fmt.Errorf(i18n.T("%q cannot name a macro"), noMacro)
	}
	return nil
}

// tn5250Cache is tn5250File as last read.
type tn5250Cache struct {
	mu    sync.Mutex
	read  bool
	when  time.Time
	size  int64
	saved tn5250Saved
	keys  map[string]string
	err   error
}

var errNoStore = i18n.Error("saved profiles are unavailable")

// load reads the file again if it changed. The caller holds c.mu. An
// unreadable file gives the defaults and the error.
func (c *tn5250Cache) load(path string) {
	var when time.Time
	size := int64(-1)
	info, err := os.Stat(path)
	if err == nil {
		when, size = info.ModTime(), info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		c.read, c.saved, c.keys = false, tn5250Saved{}, vt5250.DefaultKeys()
		c.err = err
		return
	}
	if c.read && when.Equal(c.when) && size == c.size {
		return
	}
	c.read, c.when, c.size = true, when, size
	c.saved, c.err = readTN5250(path)
	c.keys = vt5250.Keys(c.saved.Keys)
}

func readTN5250(path string) (tn5250Saved, error) {
	var saved tn5250Saved
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return saved, nil
	}
	if err != nil {
		return saved, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxTN5250File+1))
	if err == nil && len(raw) > maxTN5250File {
		err = errors.New(i18n.T("the file is too large"))
	}
	if err == nil {
		err = json.Unmarshal(raw, &saved)
	}
	if err == nil {
		err = saved.validate()
	}
	if err != nil {
		return tn5250Saved{}, fmt.Errorf(i18n.T("5250 macros and keys in %s cannot be read; fix or move the file: %w"), path, err)
	}
	return saved, nil
}

func (w *workspace) tn5250Path() string {
	if w.store == nil {
		return ""
	}
	return filepath.Join(w.store.Dir(), tn5250File)
}

// tn5250Data returns the macros and the keys in effect. Do not change them.
func (w *workspace) tn5250Data() (tn5250Saved, map[string]string, error) {
	path := w.tn5250Path()
	if path == "" {
		return tn5250Saved{}, vt5250.DefaultKeys(), errNoStore
	}
	w.tn5250.mu.Lock()
	defer w.tn5250.mu.Unlock()
	w.tn5250.load(path)
	return w.tn5250.saved, w.tn5250.keys, w.tn5250.err
}

// editTN5250 changes the file. One that cannot be read is left as it is.
func (w *workspace) editTN5250(edit func(*tn5250Saved) error) error {
	path := w.tn5250Path()
	if path == "" {
		return errNoStore
	}
	w.tn5250.mu.Lock()
	defer w.tn5250.mu.Unlock()
	saved, err := readTN5250(path)
	if err != nil {
		return err
	}
	if err := edit(&saved); err != nil {
		return err
	}
	if err := saved.validate(); err != nil {
		return err
	}
	var raw bytes.Buffer
	if err := json.NewEncoder(&raw).Encode(saved); err != nil {
		return err
	}
	if raw.Len() > maxTN5250File {
		return errors.New(i18n.T("the macros are too large to save"))
	}
	if err := storage.ReplacePrivateFile(path, raw.Bytes()); err != nil {
		return err
	}
	w.tn5250.read = false
	return nil
}

// Binding and Macro make the workspace a vt5250.Library.
func (w *workspace) Binding(key string) string {
	_, keys, _ := w.tn5250Data()
	return keys[key]
}

func (w *workspace) View() vt5250.View {
	saved, _, _ := w.tn5250Data()
	return saved.View
}

func (w *workspace) editView(edit func(*vt5250.View)) error {
	return w.editTN5250(func(s *tn5250Saved) error { edit(&s.View); return nil })
}

func (w *workspace) Macro(name string) (vt5250.Macro, bool) {
	saved, _, _ := w.tn5250Data()
	if i := saved.macro(name); i >= 0 {
		return saved.Macros[i], true
	}
	return vt5250.Macro{}, false
}

func (w *workspace) macroNames() []string {
	saved, _, _ := w.tn5250Data()
	names := make([]string, len(saved.Macros))
	for i, m := range saved.Macros {
		names[i] = m.Name
	}
	return names
}

func (w *workspace) saveMacro(name string, steps []vt5250.Step) error {
	if len(steps) == 0 {
		return errors.New(i18n.T("nothing is recorded yet"))
	}
	return w.editTN5250(func(s *tn5250Saved) error {
		s.Macros = append(s.Macros, vt5250.Macro{Name: name, Steps: steps})
		return nil
	})
}

// renameMacro renames a macro, or deletes it when to is "", with its key
// bindings and the hosts that run it.
func (w *workspace) renameMacro(from, to string) error {
	err := w.editTN5250(func(s *tn5250Saved) error {
		i := s.macro(from)
		if i < 0 {
			return errors.New(i18n.T("the macro no longer exists"))
		}
		if to == "" {
			s.Macros = slices.Delete(s.Macros, i, i+1)
		} else {
			s.Macros[i].Name = to
		}
		for key, binding := range s.Keys {
			if binding == vt5250.MacroBinding+from {
				if to == "" {
					delete(s.Keys, key)
				} else {
					s.Keys[key] = vt5250.MacroBinding + to
				}
			}
		}
		return nil
	})
	if err != nil || !slices.ContainsFunc(w.store.Snapshot().Hosts, func(h storage.Host) bool { return h.Macro == from }) {
		return err
	}
	return w.store.Update(func(data *storage.Data) error {
		for i := range data.Hosts {
			if data.Hosts[i].Macro == from {
				data.Hosts[i].Macro = to
			}
		}
		return nil
	})
}

// bindKey binds key to an action or a macro, or unbinds it with "".
func (w *workspace) bindKey(key, binding string) error {
	return w.editTN5250(func(s *tn5250Saved) error {
		if s.Keys == nil {
			s.Keys = map[string]string{}
		}
		if binding == vt5250.DefaultKeys()[key] {
			delete(s.Keys, key)
		} else {
			s.Keys[key] = binding
		}
		return nil
	})
}

func (w *workspace) resetKeys() error {
	return w.editTN5250(func(s *tn5250Saved) error { s.Keys = nil; return nil })
}

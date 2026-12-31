package vt5250

import (
	"fmt"
	"strconv"
	"strings"

	"kaliumterm/i18n"
)

// Action is one 5250 function. Keys, keypad buttons and macros name it.
type Action struct {
	Name, Label string              // Name is stored in macros and key bindings
	do          func(Session) error // nil for what the app does
}

var errNoCommandLine = i18n.Error("not on a command line")

// appActions are done by the app, on a Terminal's Event.
var appActions = []Action{
	{Name: "copy-screen", Label: i18n.K("Copy screen")},
	{Name: "copy-selection", Label: i18n.K("Copy selected area")},
	{Name: "sum-area", Label: i18n.K("Sum selected area")},
	{Name: "save-text", Label: i18n.K("Save screen as text")},
	{Name: "save-png", Label: i18n.K("Save screen as PNG image")},
	{Name: "print-pdf", Label: i18n.K("Print screen to PDF")},
	{Name: "hex-map", Label: i18n.K("Hex map of the code page")},
	{Name: "toggle-hotspots", Label: i18n.K("Toggle hotspots")},
	{Name: "toggle-ruler", Label: i18n.K("Toggle ruler")},
	{Name: "toggle-crosshair", Label: i18n.K("Toggle crosshair")},
	{Name: "toggle-separators", Label: i18n.K("Toggle column separators")},
}

// prefixAction is the command prefix, which only keys can name.
const prefixAction = "prefix"

var actions = func() []Action {
	list := []Action{
		{"enter", i18n.K("Enter"), Session.Enter},
		{"newline", i18n.K("New line"), Session.Newline},
		{"tab", i18n.K("Next field"), Session.Tab},
		{"backtab", i18n.K("Previous field"), Session.BackTab},
		{"home", i18n.K("First input field"), Session.Home},
		{"up", i18n.K("Cursor up"), Session.Up},
		{"down", i18n.K("Cursor down"), Session.Down},
		{"left", i18n.K("Cursor left"), Session.Left},
		{"right", i18n.K("Cursor right"), Session.Right},
		{"backspace", i18n.K("Backspace"), Session.Backspace},
		{"delete", i18n.K("Delete character"), Session.Delete},
		{"insert", i18n.K("Toggle insert mode"), Session.Insert},
		{"field-exit", i18n.K("Field exit"), Session.FieldExit},
		{"field-minus", i18n.K("Field minus"), Session.FieldMinus},
		{"erase-eof", i18n.K("Erase to end of field"), Session.EraseEOF},
		{"erase-input", i18n.K("Erase input"), Session.EraseInput},
		{"dup", i18n.K("Duplicate"), Session.Dup},
		{"reset", i18n.K("Reset"), Session.Reset},
		{"clear", i18n.K("Clear"), Session.Clear},
		{"help", i18n.K("Help"), Session.Help},
		{"print", i18n.K("Print"), Session.Print},
		// The host rolls the text up to page down.
		{"roll-up", i18n.K("Roll up (page down)"), Session.PageDown},
		{"roll-down", i18n.K("Roll down (page up)"), Session.PageUp},
		{"roll-left", i18n.K("Roll left"), Session.RollLeft},
		{"roll-right", i18n.K("Roll right"), Session.RollRight},
		{"next-word", i18n.K("Next word"), Session.NextWord},
		{"prev-word", i18n.K("Previous word"), Session.PrevWord},
		{"attn", i18n.K("Attention"), Session.Attn},
		{"sysreq", i18n.K("System request"), Session.SysReq},
		{"display-messages", i18n.K("Display messages"), displayMessages},
	}
	for n := 1; n <= 24; n++ {
		list = append(list, Action{fmt.Sprintf("f%d", n), fmt.Sprintf("Command function %d", n),
			func(s Session) error { return s.PF(n) }})
	}
	for n := 1; n <= 3; n++ {
		list = append(list, Action{fmt.Sprintf("pa%d", n), fmt.Sprintf("Program attention %d", n),
			func(s Session) error { return s.PA(n) }})
	}
	return append(append(list, appActions...), Action{prefixAction, i18n.K("Command prefix"), nil})
}()

// Title is the action's label in the interface's language.
func (a Action) Title() string {
	for prefix, format := range map[string]string{"f": i18n.K("Command function %d"), "pa": i18n.K("Program attention %d")} {
		if n, err := strconv.Atoi(strings.TrimPrefix(a.Name, prefix)); err == nil && strings.HasPrefix(a.Name, prefix) {
			return i18n.T(format, n)
		}
	}
	return i18n.T(a.Label)
}

// Actions lists the actions a key can be bound to.
func Actions() []Action { return actions }

func action(name string) (Action, bool) {
	for _, a := range actions {
		if a.Name == name {
			return a, true
		}
	}
	return Action{}, false
}

// MacroBinding starts the binding of a key that plays a macro.
const MacroBinding = "macro:"

// DefaultKeys maps key names to actions. See the README's 5250 key table.
func DefaultKeys() map[string]string {
	keys := map[string]string{
		"Enter": "enter", "Tab": "tab", "Shift+Tab": "backtab", "Home": "home",
		"Up": "up", "Down": "down", "Left": "left", "Right": "right",
		"Backspace": "backspace", "Delete": "delete", "Insert": "insert", "Alt+I": "insert",
		"PgUp": "roll-down", "PgDn": "roll-up", "Ctrl+PgUp": "roll-left", "Ctrl+PgDn": "roll-right",
		"Ctrl+Left": "prev-word", "Ctrl+Right": "next-word",
		"Esc": "reset", "Alt+R": "reset",
		"Ctrl+X": "field-exit", "Ctrl+K": "field-minus",
		"End": "erase-eof", "Ctrl+E": "erase-eof",
		"Shift+Enter": "newline", "Ctrl+Enter": "newline", "Alt+N": "newline", "Ctrl+N": "newline", "Ctrl+J": "newline",
		"Alt+C": "clear", "Ctrl+L": "clear",
		"Alt+A": "attn", "Alt+S": "sysreq", "Ctrl+O": "sysreq", "Ctrl+U": "help",
		"Alt+D": "dup", "Alt+E": "erase-input",
		"Ctrl+A": prefixAction,
	}
	for i, r := range "1234567890-=" { // after Esc, F1 to F12
		keys["Alt+"+string(r)] = fmt.Sprintf("f%d", i+1)
	}
	for n := 1; n <= 12; n++ {
		keys[fmt.Sprintf("F%d", n)] = fmt.Sprintf("f%d", n)
		keys[fmt.Sprintf("Shift+F%d", n)] = fmt.Sprintf("f%d", n+12)
	}
	return keys
}

// Keys is DefaultKeys with a user's changes: a key mapped to "" is unbound.
func Keys(changes map[string]string) map[string]string {
	keys := DefaultKeys()
	for key, binding := range changes {
		if binding == "" {
			delete(keys, key)
		} else {
			keys[key] = binding
		}
	}
	return keys
}

// KnownBinding reports whether binding names an action or a macro.
func KnownBinding(binding string) bool {
	if len(binding) > len(MacroBinding) && binding[:len(MacroBinding)] == MacroBinding {
		return true
	}
	_, ok := action(binding)
	return ok
}

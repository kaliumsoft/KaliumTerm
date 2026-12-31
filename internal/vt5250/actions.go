package vt5250

import (
	"errors"
	"fmt"
)

// Action is one 5250 function. Keys, keypad buttons and macros name it.
type Action struct {
	Name, Label string              // Name is stored in macros and key bindings
	do          func(Session) error // nil for what the app does
}

var errNoCommandLine = errors.New("not on a command line")

// appActions are done by the app, on a Terminal's Event.
var appActions = []Action{
	{Name: "copy-screen", Label: "Copy screen"},
	{Name: "copy-selection", Label: "Copy selected area"},
	{Name: "sum-area", Label: "Sum selected area"},
	{Name: "save-text", Label: "Save screen as text"},
	{Name: "save-png", Label: "Save screen as PNG image"},
	{Name: "print-pdf", Label: "Print screen to PDF"},
	{Name: "hex-map", Label: "Hex map of the code page"},
	{Name: "toggle-hotspots", Label: "Toggle hotspots"},
	{Name: "toggle-ruler", Label: "Toggle ruler"},
	{Name: "toggle-crosshair", Label: "Toggle crosshair"},
	{Name: "toggle-separators", Label: "Toggle column separators"},
}

// prefixAction is the command prefix, which only keys can name.
const prefixAction = "prefix"

var actions = func() []Action {
	list := []Action{
		{"enter", "Enter", Session.Enter},
		{"newline", "New line", Session.Newline},
		{"tab", "Next field", Session.Tab},
		{"backtab", "Previous field", Session.BackTab},
		{"home", "First input field", Session.Home},
		{"up", "Cursor up", Session.Up},
		{"down", "Cursor down", Session.Down},
		{"left", "Cursor left", Session.Left},
		{"right", "Cursor right", Session.Right},
		{"backspace", "Backspace", Session.Backspace},
		{"delete", "Delete character", Session.Delete},
		{"insert", "Toggle insert mode", Session.Insert},
		{"field-exit", "Field exit", Session.FieldExit},
		{"field-minus", "Field minus", Session.FieldMinus},
		{"erase-eof", "Erase to end of field", Session.EraseEOF},
		{"erase-input", "Erase input", Session.EraseInput},
		{"dup", "Duplicate", Session.Dup},
		{"reset", "Reset", Session.Reset},
		{"clear", "Clear", Session.Clear},
		{"help", "Help", Session.Help},
		{"print", "Print", Session.Print},
		// The host rolls the text up to page down.
		{"roll-up", "Roll up (page down)", Session.PageDown},
		{"roll-down", "Roll down (page up)", Session.PageUp},
		{"roll-left", "Roll left", Session.RollLeft},
		{"roll-right", "Roll right", Session.RollRight},
		{"next-word", "Next word", Session.NextWord},
		{"prev-word", "Previous word", Session.PrevWord},
		{"attn", "Attention", Session.Attn},
		{"sysreq", "System request", Session.SysReq},
		{"display-messages", "Display messages", displayMessages},
	}
	for n := 1; n <= 24; n++ {
		list = append(list, Action{fmt.Sprintf("f%d", n), fmt.Sprintf("Command function %d", n),
			func(s Session) error { return s.PF(n) }})
	}
	for n := 1; n <= 3; n++ {
		list = append(list, Action{fmt.Sprintf("pa%d", n), fmt.Sprintf("Program attention %d", n),
			func(s Session) error { return s.PA(n) }})
	}
	return append(append(list, appActions...), Action{prefixAction, "Command prefix", nil})
}()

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

package native

import (
	"runtime"
	"strings"

	"github.com/egoist/mygo/plugins/terminal"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// specialKeys are the names vt5250 gives the keys that type nothing.
var specialKeys = map[ui.Key]string{
	ui.KeyEnter: "Enter", ui.KeyTab: "Tab", ui.KeyBackspace: "Backspace", ui.KeyEscape: "Esc",
	ui.KeyInsert: "Insert", ui.KeyDelete: "Delete", ui.KeyHome: "Home", ui.KeyEnd: "End",
	ui.KeyPageUp: "PgUp", ui.KeyPageDown: "PgDn",
	ui.KeyUp: "Up", ui.KeyDown: "Down", ui.KeyLeft: "Left", ui.KeyRight: "Right",
	ui.KeyF1: "F1", ui.KeyF2: "F2", ui.KeyF3: "F3", ui.KeyF4: "F4", ui.KeyF5: "F5", ui.KeyF6: "F6",
	ui.KeyF7: "F7", ui.KeyF8: "F8", ui.KeyF9: "F9", ui.KeyF10: "F10", ui.KeyF11: "F11", ui.KeyF12: "F12",
}

var symbolKeys = map[ui.Key]string{
	ui.KeyMinus: "-", ui.KeyEqual: "=", ui.KeyComma: ",", ui.KeyPeriod: ".", ui.KeySlash: "/",
	ui.KeySemicolon: ";", ui.KeyQuote: "'", ui.KeyBracketLeft: "[", ui.KeyBracketRight: "]",
	ui.KeyBackslash: "\\", ui.KeyBackquote: "`",
}

var (
	refuseText = i18n.K("That key types text. Add Ctrl or Alt.")
	refuseSame = i18n.K("A 5250 session cannot tell that combination from another key.")
	refuseApp  = i18n.K("KaliumTerm or the terminal takes that key itself.")
)

// appKey reports a key the app's menu or the terminal keeps.
func appKey(mods ui.Modifiers, key ui.Key) bool {
	if mods&ui.Super != 0 {
		return true
	}
	if mods == ui.Ctrl|ui.Shift && (key == ui.KeyT || key == ui.KeyN || key == ui.KeyL || key == ui.KeyW) ||
		mods == ui.Ctrl && key == ui.KeyComma {
		return true
	}
	for _, b := range terminal.DefaultKeybinds() {
		// Performable scrolling and clearing leave full-screen programs alone.
		if b.Mods == mods && b.Key == key && (!b.Performable || b.Action == terminal.ActionCopy || b.Action == terminal.ActionPaste) {
			return true
		}
	}
	return false
}

// keyName names the key pressed as a 5250 session reads it, or says why it
// cannot be bound.
func keyName(mods ui.Modifiers, key ui.Key) (name, refusal string) {
	if appKey(mods, key) {
		return "", i18n.T(refuseApp)
	}
	prefix := func(key string) string {
		if mods&ui.Shift != 0 {
			key = "Shift+" + key
		}
		if mods&ui.Alt != 0 {
			key = "Alt+" + key
		}
		if mods&ui.Ctrl != 0 {
			key = "Ctrl+" + key
		}
		return key
	}
	if special := specialKeys[key]; special != "" {
		switch key {
		case ui.KeyBackspace, ui.KeyEscape:
			if mods != 0 {
				return "", i18n.T(refuseSame)
			}
		case ui.KeyTab:
			if mods != 0 && mods != ui.Shift {
				return "", i18n.T(refuseSame)
			}
		case ui.KeyEnter:
			if mods&ui.Alt != 0 {
				return "", i18n.T(refuseSame)
			}
		}
		return prefix(special), ""
	}
	char := symbolKeys[key]
	letter := key >= ui.KeyA && key <= ui.KeyZ
	switch {
	case letter:
		char = string(rune('A' + key - ui.KeyA))
	case key >= ui.Key0 && key <= ui.Key9:
		char = string(rune('0' + key - ui.Key0))
	case key == ui.KeySpace:
		char = "Space"
	}
	if char == "" {
		return "", i18n.T("That key cannot be bound.")
	}
	switch mods {
	case 0, ui.Shift:
		return "", i18n.T(refuseText)
	case ui.Ctrl:
		// Ctrl+H, I and M are Backspace, Tab and Enter.
		if letter && !strings.ContainsAny(char, "HIM") {
			return "Ctrl+" + char, ""
		}
	case ui.Alt:
		// Esc [ and Esc ] start sequences of their own. On macOS, Option
		// types characters.
		if runtime.GOOS != "darwin" && char != "[" && char != "]" {
			return "Alt+" + char, ""
		}
	case ui.Alt | ui.Shift:
		// Esc O and Esc P start sequences too, and Shift with another
		// key depends on the layout.
		if runtime.GOOS != "darwin" && letter && char != "O" && char != "P" {
			return "Alt+Shift+" + char, ""
		}
	}
	return "", i18n.T(refuseSame)
}

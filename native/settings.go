package native

import (
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"os/exec"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// The Settings window, after Termius's: sections in a sidebar, and each
// change saved and applied to the open terminals at once.

// settingsSections are the sections of the Settings sidebar.
var settingsSections = []string{i18n.K("Appearance"), i18n.K("Terminal"), i18n.K("Connections"), i18n.K("Serial"), "5250"}

// terminalFontChoices are monospace fonts common on Windows, macOS and
// Linux. The font box takes any installed family typed into it as well.
var terminalFontChoices = []string{
	"Consolas", "Cascadia Mono", "Cascadia Code", "JetBrains Mono", "Fira Code", "Source Code Pro",
	"Hack", "IBM Plex Mono", "Ubuntu Mono", "DejaVu Sans Mono", "Menlo", "SF Mono", "Courier New", "Lucida Console",
}

var (
	termTypeChoices = []string{"xterm-256color", "xterm", "screen-256color", "tmux-256color", "linux", "vt220", "vt100"}
	baudChoices     = []string{"300", "1200", "2400", "4800", "9600", "19200", "38400", "57600", "115200", "230400", "460800", "921600"}
	themeModes      = []string{i18n.K("Dark"), i18n.K("Light"), i18n.K("Match system")}
)

// localShellChoices are the common shells installed here. The shell box
// takes any other program typed into it as well.
func localShellChoices() []string {
	candidates := []string{"bash", "zsh", "fish", "csh", "tcsh", "ksh", "sh"}
	if runtime.GOOS == "windows" {
		candidates = []string{"cmd.exe", "powershell.exe", "pwsh.exe", "wsl.exe"}
	}
	var found []string
	for _, shell := range candidates {
		if _, err := exec.LookPath(shell); err == nil {
			found = append(found, shell)
		}
	}
	return found
}

// settingsState is the state of the Settings window, a window of its own
// that can be moved away from the terminals it changes.
type settingsState struct {
	target   *ui.Signal[*tab]
	open     *ui.Signal[bool]
	section  *ui.Signal[string]
	problem  *ui.Signal[string]
	window   *mygo.Window
	frame    *windowFrame
	midrange *midrangeSettingsState // the 5250 section
}

func newSettingsState() *settingsState {
	return &settingsState{midrange: newMidrangeSettingsState(), target: ui.NewSignal[*tab](nil), open: ui.NewSignal(false), section: ui.NewSignal(settingsSections[0]), problem: ui.NewSignal("")}
}

// openSettings opens the Settings window, or brings it to the front.
func (a *nativeApp) openSettings() { a.openSettingsFor(nil) }

func (a *nativeApp) openSettingsFor(t *tab) {
	if a.settings.target.Peek() != t {
		a.settings.section.Set(settingsSections[0])
		a.settings.target.Set(t)
		a.settings.problem.Set("")
	}
	st := a.settings
	if st.window != nil {
		st.window.Show()
		st.window.Focus()
		return
	}
	st.problem.Set("")
	st.open.Set(true)
	if a.win == nil { // no native app, as in tests: settingsView is shown by the caller
		return
	}
	st.frame = newWindowFrame(func() *mygo.Window { return st.window })
	window := mygo.NewWindow(framed(mygo.WindowOptions{
		Title: i18n.T("Settings"), Width: 900, Height: 680, MinWidth: 640, MinHeight: 420,
		Content: ui.View(a.settingsView),
	}))
	st.window = window
	st.frame.track(window)
	window.OnClosed(func() {
		a.update(func() {
			if st.window == window {
				st.window = nil
				st.open.Set(false)
			}
		})
	})
}

// closeSettings closes the Settings window.
func (a *nativeApp) closeSettings() {
	if window := a.settings.window; window != nil {
		window.Destroy()
		return
	}
	a.settings.open.Set(false)
}

// saveSettings saves the settings as edit changes them, off the main thread,
// and then shows them in the open terminals. Saves run one after another, so
// the last edit is the one kept. failed runs on the main thread when the save
// did not happen.
func (a *nativeApp) saveSettings(edit func(*storage.Settings), failed func()) {
	prev := a.group.settingsSaved
	done := make(chan struct{})
	a.group.settingsSaved = done
	go func() {
		defer close(done)
		if prev != nil {
			<-prev
		}
		settings := a.w.snapshot().Settings // with what another window saved
		edit(&settings)
		var data storage.Data
		raw, err := json.Marshal(settings)
		if err == nil {
			data, err = a.w.saveCollection("settings", raw)
		}
		a.update(func() {
			if err != nil {
				a.settings.problem.Set(i18n.T("The settings could not be saved: %s", err.Error()))
				if failed != nil {
					failed()
				}
				return
			}
			a.settings.problem.Set("")
			a.data.Set(data)
		})
	}()
}

func (a *nativeApp) currentSettings(t *tab) storage.Settings {
	if t != nil {
		if local := t.override.Get(); local != nil {
			return *local
		}
	}
	return a.data.Get().Settings
}

// setting returns the signal of a control of one setting: it holds the
// saved value, and a change to it is saved, or undone when it cannot be.
func setting[T comparable](a *nativeApp, get func(storage.Settings) T, set func(*storage.Settings, T)) *ui.Signal[T] {
	return scopedSetting(a, a.settings.target.Peek(), get, set)
}

func scopedSetting[T comparable](a *nativeApp, t *tab, get func(storage.Settings) T, set func(*storage.Settings, T)) *ui.Signal[T] {
	read := func() T { return get(a.currentSettings(t)) }
	value := ui.NewSignal(ui.Untrack(read))
	ui.Watch(read, func(saved, _ T) { value.Set(saved) })
	ui.Watch(value.Get, func(v, _ T) {
		saved := ui.Untrack(read)
		if v == saved {
			return
		}
		if t != nil {
			local := ui.Untrack(func() storage.Settings { return a.currentSettings(t) })
			set(&local, v)
			t.override.Set(&local)
			a.applyTab(t, terminalPrefsOf(local))
		} else {
			a.saveSettings(func(s *storage.Settings) { set(s, v) }, func() { value.Set(ui.Untrack(read)) })
		}
	})
	return value
}

// choiceSetting is the index, for a Segmented control, of a setting that is
// one of choices.
func choiceSetting(a *nativeApp, choices []string, get func(storage.Settings) string, set func(*storage.Settings, string)) *ui.Signal[int] {
	return setting(a, func(s storage.Settings) int { return max(0, slices.Index(choices, get(s))) },
		func(s *storage.Settings, i int) { set(s, choices[i]) })
}

// settingsView is the content of the Settings window.
func (a *nativeApp) settingsView() {
	st := a.settings
	a.applyChrome(ui.Current())
	frame := st.frame
	if frame == nil {
		frame = newWindowFrame(func() *mygo.Window { return nil })
	}
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		frame.titleBar(func() { ui.Text(i18n.T("Settings")).Style(titleStyle); ui.Spacer() })
		ui.DynamicOn(st.target.Get, func(t *tab) {
			sections := settingsSections
			if t != nil {
				sections = settingsSections[:2]
				ui.Row().Style(toolbarStyle).Children(func() {
					ui.Text(func() string { return i18n.T("Session settings · %s", t.title.Get()) }).Style(titleStyle, s.Grow(1), s.MinWidth(0))
					ui.Button(i18n.T("Use global settings")).OnClick(func() { t.override.Set(nil); a.applyTab(t, a.prefs) })
				})
			}
			ui.Row().Style(settingsBody).Children(func() {
				ui.Sidebar(st.section, func() {
					for _, section := range sections {
						ui.SidebarItem(section, nil, i18n.T(section))
					}
				}).Label(i18n.T("Settings sections")).Style(settingsSidebar)
				// A ScrollView per section: each shows from the top.
				ui.DynamicOn(st.section.Get, func(section string) {
					ui.ScrollView().Style(settingsPane).Children(func() {
						ui.Column().Style(settingsPage).Children(func() {
							switch section {
							case "Terminal":
								a.terminalSettings()
							case "Connections":
								a.connectionSettings()
							case "Serial":
								a.serialSettings()
							case "5250":
								a.midrangeSettings()
							default:
								a.appearanceSettings()
							}
						})
					})
				})
			})
		})
		ui.Row().Style(settingsFooter).Children(func() {
			ui.Show(func() bool { return st.problem.Get() != "" }, func() {
				ui.Text(st.problem).Style(errorText, s.Grow(1), s.MinWidth(0))
			})
			ui.Spacer()
			ui.Button(i18n.T("Done")).Label(i18n.T("Close settings")).OnClick(a.closeSettings)
		})
	})
}

func (a *nativeApp) appearanceSettings() {
	t := a.settings.target.Peek()
	if t == nil {
		settingsHeading(i18n.T("Interface"))
		mode := setting(a, func(s storage.Settings) int {
			switch {
			case s.UIFollowSystem:
				return 2
			case s.LightUI:
				return 1
			}
			return 0
		}, func(s *storage.Settings, mode int) { s.UIFollowSystem, s.LightUI = mode == 2, mode == 1 })
		settingRow(i18n.T("Theme"), i18n.T("The colors of the window around the terminals."), func() {
			ui.Segmented(mode, trAll(themeModes)...).Label(i18n.T("Interface theme"))
		})
		a.languageSetting()
	}
	settingsHeading(i18n.T("Terminal theme"))
	scheme := setting(a, func(s storage.Settings) string { return paletteNamed(s.ColorScheme).Name },
		func(s *storage.Settings, name string) { s.ColorScheme = name })
	ui.Row().Style(themeGrid).Role(ui.RoleRadioGroup).Label(i18n.T("Terminal theme")).Children(func() {
		for _, palette := range terminalPalettes {
			themeCard(palette, scheme)
		}
	})

	settingsHeading(i18n.T("Font"))
	family := setting(a, func(s storage.Settings) string { return s.FontFamily }, func(s *storage.Settings, f string) { s.FontFamily = f })
	settingRow(i18n.T("Font family"), i18n.T("Any installed font; characters it lacks come from Consolas or Menlo."), func() {
		ui.Combobox(family, terminalFontChoices).Placeholder(i18n.T("Consolas (default)")).Label(i18n.T("Font family")).Style(s.Width(220))
	})
	size := setting(a, func(s storage.Settings) float64 { return float64(max(10, min(32, s.FontSize))) },
		func(s *storage.Settings, v float64) { s.FontSize = float32(v) })
	settingRow(i18n.T("Font size"), "", func() {
		numberStepper(size, 10, 32, 1, i18n.T("Font size"), func(v float64) string { return fmt.Sprintf("%g pt", v) })
	})
	lineHeight := setting(a, func(s storage.Settings) float64 { return float64(max(1, min(2, s.LineHeight))) },
		func(s *storage.Settings, v float64) { s.LineHeight = float32(v) })
	settingRow(i18n.T("Line height"), "", func() {
		numberStepper(lineHeight, 1, 2, 0.1, i18n.T("Line height"), func(v float64) string { return fmt.Sprintf("%.1f×", v) })
	})
	ligatures := setting(a, func(s storage.Settings) bool { return s.Ligatures }, func(s *storage.Settings, on bool) { s.Ligatures = on })
	settingSwitch(i18n.T("Ligatures"), i18n.T("Join symbols such as -> and != in fonts that have them, as Fira Code and Cascadia Code."), ligatures)

	settingsHeading(i18n.T("Preview"))
	ui.DynamicOn(func() terminalPrefs { return terminalPrefsOf(a.currentSettings(t)) }, terminalPreview)
}

func (a *nativeApp) terminalSettings() {
	settingsHeading(i18n.T("Cursor"))
	cursor := choiceSetting(a, []string{"Block", "Bar", "Underline"},
		func(s storage.Settings) string { return s.Cursor }, func(s *storage.Settings, c string) { s.Cursor = c })
	settingRow(i18n.T("Cursor shape"), "", func() {
		ui.Segmented(cursor, i18n.T("Block"), i18n.T("Bar"), i18n.T("Underline")).Label(i18n.T("Cursor shape"))
	})
	blink := setting(a, func(s storage.Settings) bool { return s.CursorBlink }, func(s *storage.Settings, on bool) { s.CursorBlink = on })
	settingSwitch(i18n.T("Blinking cursor"), "", blink)

	settingsHeading(i18n.T("Mouse and clipboard"))
	copySelect := setting(a, func(s storage.Settings) bool { return s.CopyOnSelect }, func(s *storage.Settings, on bool) { s.CopyOnSelect = on })
	settingSwitch(i18n.T("Copy on select"), i18n.T("Selecting text copies it to the clipboard."), copySelect)
	paste := setting(a, func(s storage.Settings) bool { return s.RightClickPaste }, func(s *storage.Settings, on bool) { s.RightClickPaste = on })
	settingSwitch(i18n.T("Right-click paste"), i18n.T("A right-click pastes; without copy on select it copies a selection first."), paste)
	links := setting(a, func(s storage.Settings) bool { return s.OpenLinks }, func(s *storage.Settings, on bool) { s.OpenLinks = on })
	settingSwitch(i18n.T("Open links"), i18n.T("Ctrl+click an http or https link to open it in the browser, or a file path in an SSH session to download it."), links)
	if a.settings.target.Peek() == nil {
		a.downloadFolderSetting()
	}
	clipboard := setting(a, func(s storage.Settings) bool { return s.ClipboardWrite }, func(s *storage.Settings, on bool) { s.ClipboardWrite = on })
	settingSwitch(i18n.T("Programs can copy"), i18n.T("Let programs, such as tmux or vim over SSH, set the clipboard. Only for hosts you trust."), clipboard)

	settingsHeading(i18n.T("Scrollback"))
	scrollback := setting(a, func(s storage.Settings) float64 { return float64(min(s.Scrollback, 100_000)) },
		func(s *storage.Settings, v float64) { s.Scrollback = uint(v) })
	settingRow(i18n.T("Scrollback lines"), i18n.T("Lines kept above the screen, up to 100,000."), func() {
		ui.NumberInput(scrollback, 0, 100_000, 1000).Label(i18n.T("Scrollback lines")).Style(s.Width(140))
	})

	if a.settings.target.Peek() != nil {
		return
	}
	settingsHeading(i18n.T("Sessions"))
	ask := setting(a, func(s storage.Settings) bool { return !s.SkipCloseConfirm }, func(s *storage.Settings, on bool) { s.SkipCloseConfirm = !on })
	settingSwitch(i18n.T("Confirm closing"), i18n.T("Ask before closing a running session. Saved hosts can also skip it one by one."), ask)
}

// languageSetting chooses the language of the interface, "" for the system's.
func (a *nativeApp) languageSetting() {
	language := setting(a, func(s storage.Settings) string { return s.Language }, func(s *storage.Settings, code string) { s.Language = code })
	codes, names := []string{""}, map[string]string{"": i18n.T("System default")}
	for _, l := range i18n.Languages() {
		codes = append(codes, l.Code)
		names[l.Code] = l.Name
	}
	settingRow(i18n.T("Language"), i18n.T("Takes effect after restarting KaliumTerm."), func() {
		ui.SelectNamed(language, codes, func(code string) string { return cmp.Or(names[code], code) }).
			Label(i18n.T("Language")).Style(s.Width(220))
	})
}

// downloadFolderSetting is a global setting: sessions do not have their own.
func (a *nativeApp) downloadFolderSetting() {
	saved := func() string { return a.data.Get().Settings.DownloadFolder }
	save := func(folder string) {
		a.saveSettings(func(s *storage.Settings) { s.DownloadFolder = folder }, nil)
	}
	ui.Row().Style(settingRowStyle).Children(func() {
		ui.Column().Style(settingText).Children(func() {
			ui.Text(i18n.T("Download folder"))
			ui.Text(func() string {
				folder, missing, err := downloadFolder(saved())
				switch {
				case err != nil:
					return err.Error()
				case missing:
					return i18n.T("%s is not there. Downloads go to %s", plainText(saved()), plainText(folder))
				}
				return plainText(folder)
			}).Style(smallMuted, s.BreakAll(true))
		})
		ui.Row().Style(settingControl, s.Gap(8)).Children(func() {
			folderButtons(saved, func() {
				from, _, _ := downloadFolder(saved())
				a.chooseFolder(a.settings.window, from, save)
			}, func() { save("") }, i18n.T("The system's Downloads folder is already in use."), i18n.T("Download to the system's Downloads folder."))
		})
	})
}

// folderButtons choose a download folder, or go back to the default one,
// which the second is disabled for while unused.
func folderButtons(saved func() string, choose, useDefault func(), unused, back string) {
	ui.Button(i18n.T("Choose…")).Label(i18n.T("Choose download folder")).OnClick(choose)
	ui.Button(i18n.T("Use default")).Disabled(func() bool { return saved() == "" }).
		Tooltip(func() string {
			if saved() == "" {
				return unused
			}
			return back
		}).OnClick(useDefault)
}

func (a *nativeApp) connectionSettings() {
	settingsHeading(i18n.T("SSH and Telnet"))
	termType := setting(a, func(s storage.Settings) string { return s.TermType }, func(s *storage.Settings, t string) { s.TermType = t })
	settingRow(i18n.T("Terminal type"), i18n.T("The TERM a server is told, when a host sets none."), func() {
		ui.Combobox(termType, termTypeChoices).Label(i18n.T("Terminal type")).Style(s.Width(220))
	})
	keepalive := setting(a, func(s storage.Settings) float64 { return float64(min(s.KeepaliveSecs, 3600)) },
		func(s *storage.Settings, v float64) { s.KeepaliveSecs = uint64(v) })
	settingRow(i18n.T("Keepalive interval"), i18n.T("Seconds between SSH and 5250 keepalives; 0 turns them off."), func() {
		ui.NumberInput(keepalive, 0, 3600, 5).Label(i18n.T("Keepalive interval")).Style(s.Width(140))
	})

	settingsHeading(i18n.T("Telnet login"))
	userPrompts := setting(a, func(s storage.Settings) string { return s.TelnetUserPrompts }, func(s *storage.Settings, p string) { s.TelnetUserPrompts = p })
	settingRow(i18n.T("Extra username prompts"), i18n.T("Answered with the host's username, besides login, username and user. Separate them with commas."), func() {
		ui.TextInput(userPrompts).Placeholder(i18n.T("Benutzer, User ID")).Label(i18n.T("Extra username prompts")).Style(s.Width(260))
	})
	passwordPrompts := setting(a, func(s storage.Settings) string { return s.TelnetPasswordPrompts }, func(s *storage.Settings, p string) { s.TelnetPasswordPrompts = p })
	settingRow(i18n.T("Extra password prompts"), i18n.T("Answered with the host's saved password, besides password. Telnet sends both unencrypted."), func() {
		ui.TextInput(passwordPrompts).Placeholder(i18n.T("Kennwort, Passcode")).Label(i18n.T("Extra password prompts")).Style(s.Width(260))
	})

	settingsHeading(i18n.T("Local terminal"))
	shells := localShellChoices()
	shell := setting(a, func(s storage.Settings) string { return s.LocalShell }, func(s *storage.Settings, p string) { s.LocalShell = p })
	settingRow(i18n.T("Shell"), i18n.T("The program a local shell runs; empty for the system's."), func() {
		suggestInput(shell, func() []string { return shells }).Placeholder(i18n.T("System default")).Label(i18n.T("Local shell")).Style(s.Width(260))
	})
}

func (a *nativeApp) serialSettings() {
	settingsHeading(i18n.T("Serial defaults"))
	path := setting(a, func(s storage.Settings) string { return s.Serial.Path }, func(s *storage.Settings, p string) { s.Serial.Path = p })
	settingRow(i18n.T("Device"), "", func() {
		ui.TextInput(path).Placeholder(i18n.T("COM3 or /dev/ttyUSB0")).Label(i18n.T("Serial device")).Style(s.Width(220))
	})
	baud := setting(a, func(s storage.Settings) string { return strconv.FormatUint(uint64(s.Serial.Baud), 10) }, func(s *storage.Settings, v string) {
		if n, err := strconv.ParseUint(v, 10, 32); err == nil && n > 0 {
			s.Serial.Baud = uint32(n)
		}
	})
	settingRow(i18n.T("Baud rate"), "", func() {
		ui.Combobox(baud, baudChoices).Label(i18n.T("Baud rate")).Style(s.Width(140))
	})
	dataBits := choiceSetting(a, []string{"5", "6", "7", "8"}, func(s storage.Settings) string { return strconv.Itoa(int(s.Serial.DataBits)) },
		func(s *storage.Settings, v string) { n, _ := strconv.ParseUint(v, 10, 8); s.Serial.DataBits = uint8(n) })
	settingRow(i18n.T("Data bits"), "", func() { ui.Segmented(dataBits, "5", "6", "7", "8").Label(i18n.T("Data bits")) })
	stopBits := choiceSetting(a, []string{"1", "2"}, func(s storage.Settings) string { return strconv.Itoa(int(s.Serial.StopBits)) },
		func(s *storage.Settings, v string) { n, _ := strconv.ParseUint(v, 10, 8); s.Serial.StopBits = uint8(n) })
	settingRow(i18n.T("Stop bits"), "", func() { ui.Segmented(stopBits, "1", "2").Label(i18n.T("Stop bits")) })
	parity := choiceSetting(a, []string{"None", "Even", "Odd"}, func(s storage.Settings) string { return s.Serial.Parity },
		func(s *storage.Settings, v string) { s.Serial.Parity = v })
	settingRow(i18n.T("Parity"), "", func() { ui.Segmented(parity, i18n.T("None"), i18n.T("Even"), i18n.T("Odd")).Label(i18n.T("Parity")) })
	flow := choiceSetting(a, []string{"None", "Hardware", "Software"}, func(s storage.Settings) string { return s.Serial.Flow },
		func(s *storage.Settings, v string) { s.Serial.Flow = v })
	settingRow(i18n.T("Flow control"), "", func() {
		ui.Segmented(flow, i18n.T("None"), i18n.T("Hardware"), i18n.T("Software")).Label(i18n.T("Flow control"))
	})
	latin1 := setting(a, func(s storage.Settings) bool { return s.Serial.Latin1 }, func(s *storage.Settings, on bool) { s.Serial.Latin1 = on })
	settingSwitch(i18n.T("Latin-1"), i18n.T("Read and write Latin-1 text rather than UTF-8."), latin1)
}

func settingsHeading(title string) {
	ui.Text(title).Style(settingsHeadingStyle)
}

// settingRow lays out a setting as Termius does: its name and description
// at the start, its control at the end.
func settingRow(title, description string, control func()) {
	settingRowOf(title, description, nil, control)
}

// settingSwitch is a setting turned on and off by a switch, which a click on
// its name also flips, as on a label.
func settingSwitch(title, description string, on *ui.Signal[bool]) {
	settingRowOf(title, description, func() { on.Set(!on.Peek()) }, func() {
		ui.Switch(on, "").Label(title)
	})
}

// numberStepper is a "− value +" control: each button moves the value one
// step, within lo and hi. Up and Down on a focused button step it too.
func numberStepper(value *ui.Signal[float64], lo, hi, step float64, label string, format func(float64) string) {
	// Rounded to the step, so that 0.1 steps add up to 1.3, not 1.2999….
	stepBy := func(n float64) func() {
		return func() {
			v := math.Round((value.Peek()+n*step)/step) * step
			value.Set(min(hi, max(lo, v)))
		}
	}
	ui.Row().Group().Role(ui.RoleGroup).Label(label).Style(stepperStyle).Children(func() {
		ui.ButtonBase().Label(i18n.T("Decrease %s", strings.ToLower(label))).Style(stepperButton).
			Disabled(func() bool { return value.Get() <= lo }).OnClick(stepBy(-1)).
			Children(func() { ui.Text("−").Style(stepperGlyph) })
		ui.Text(func() string { return format(value.Get()) }).Style(stepperValue)
		ui.ButtonBase().Label(i18n.T("Increase %s", strings.ToLower(label))).Style(stepperButton).
			Disabled(func() bool { return value.Get() >= hi }).OnClick(stepBy(1)).
			Children(func() { ui.Text("+").Style(stepperGlyph) })
	})
}

func settingRowOf(title, description string, onTitle func(), control func()) {
	ui.Row().Style(settingRowStyle).Children(func() {
		ui.Column().Style(settingText).Children(func() {
			if onTitle != nil {
				ui.Text(title).Style(s.Cursor(s.CursorPointer)).OnClick(onTitle)
			} else {
				ui.Text(title)
			}
			if description != "" {
				ui.Text(description).Style(smallMuted)
			}
		})
		ui.Row().Style(settingControl).Children(control)
	})
}

// themeCard is a terminal theme of the gallery: a small terminal in its
// colors, and its name.
func themeCard(palette terminalPalette, scheme *ui.Signal[string]) {
	colors := palette.colors()
	ui.ButtonBase().Role(ui.RoleRadio).Label(palette.Name).Checked(func() bool { return scheme.Get() == palette.Name }).
		Style(themeCardStyle, s.Checked(themeCardChosen)).OnClick(func() { scheme.Set(palette.Name) }).Children(func() {
		ui.Column().Style(themeSample, s.Background(s.Hex("#"+palette.Background))).Children(func() {
			ui.Row().Style(s.Gap(4)).Children(func() {
				ui.Text("~").Style(s.TextColor(colors[4]))
				ui.Text("$ ls").Style(s.TextColor(s.Hex("#" + palette.Foreground)))
			})
			ui.Row().Style(s.Gap(3)).Children(func() {
				for _, c := range colors[1:7] {
					ui.Box().Style(themeDot, s.Background(c))
				}
			})
		})
		ui.Text(palette.Name).Style(themeName)
	})
}

// terminalPreview shows text in a terminal's font and colors.
func terminalPreview(prefs terminalPrefs) {
	palette := paletteNamed(prefs.Palette)
	colors := palette.colors()
	font := prefs.font()
	fg := s.Hex("#" + palette.Foreground)
	// No-break spaces: a text's edge spaces would be trimmed, and the
	// columns between its pieces lost.
	text := func(t string, c s.Color) { ui.Text(strings.ReplaceAll(t, " ", " ")).Style(s.TextColor(c)) }
	line := func(fn func()) {
		ui.Row().Style(s.Height(font.Size*1.3*font.LineHeight), s.Align(s.Center)).Children(fn)
	}
	ui.Column().Label(i18n.T("Preview")).Style(previewStyle, s.Background(s.Hex("#"+palette.Background)), s.Font(font.Family),
		s.FontSize(font.Size), s.TextColor(fg)).
		DrawOver(func(p *ui.Painter, r ui.Rect) { drawCRT(p, r, palette.Name) }).Children(func() {
		line(func() {
			text("user@kaliumterm", colors[2])
			text(":", fg)
			text("~/projects", colors[4])
			text("$ ls -l", fg)
		})
		line(func() {
			text("drwxr-xr-x  ", fg)
			text("src", colors[12])
			text("   -rwxr-xr-x  ", fg)
			text("build.sh", colors[10])
		})
		line(func() { text("error: ", colors[1]); text("connection refused -> retry != 0", fg) })
		line(func() { text("warning: ", colors[3]); text("https://example.com", colors[6]) })
		line(func() {
			text("$ ", fg)
			ui.Box().Style(s.Width(font.Size*0.6), s.Height(font.Size*1.2), s.Background(s.Hex("#"+palette.Cursor)))
		})
	})
}

var (
	settingsFooter       = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.Padding(10, 16, 14, 16))
	settingsBody         = s.Of(s.Direction(s.Horizontal), s.Align(s.Stretch), s.Gap(16), s.Grow(1), s.MinHeight(0), s.Padding(4, 0, 0, 16))
	settingsSidebar      = s.Of(s.Width(170), s.NoShrink(true))
	settingsPane         = s.Of(s.Grow(1), s.MinWidth(0), s.Height(s.Fill))
	settingsPage         = s.Of(s.Gap(4), s.Padding(0, 12, 12, 0))
	settingsHeadingStyle = s.Of(s.FontSize(13), s.FontWeight(s.Semibold), s.TextColor(s.Palette.TextMuted), s.Padding(14, 0, 4, 0))
	settingRowStyle      = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(16), s.Padding(8, 0),
		s.BorderWidth(0, 0, 1, 0), s.BorderColor(s.Palette.Border))
	settingText    = s.Of(s.Grow(1), s.MinWidth(0), s.Gap(2))
	settingControl = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Gap(8), s.NoShrink(true))
	stepperStyle   = s.Of(s.Direction(s.Horizontal), s.Align(s.Center), s.Radius(8), s.BorderWidth(1),
		s.BorderColor(s.Palette.Border), s.Background(s.Palette.Surface), s.NoShrink(true))
	stepperButton = s.Of(s.Width(32), s.Height(30), s.Align(s.Center), s.Justify(s.Center), s.Radius(7),
		s.TextColor(s.Palette.Text), s.Cursor(s.CursorPointer), s.Hover(s.Background(s.Palette.SurfaceHover)),
		s.Pressed(s.Background(s.Palette.SurfacePressed)), s.Disabled(s.TextColor(s.Palette.TextMuted), s.Opacity(0.4)))
	stepperGlyph   = s.Of(s.FontSize(16), s.LineHeight(1))
	stepperValue   = s.Of(s.Width(64), s.TextAlign(s.Center), s.FontWeight(s.Semibold))
	themeGrid      = s.Of(s.Direction(s.Horizontal), s.Wrap(true), s.Gap(10), s.GapY(10))
	themeCardStyle = s.Of(s.Width(150), s.Direction(s.Vertical), s.Align(s.Stretch), s.Gap(6), s.Padding(6), s.Radius(10), s.BorderWidth(2), s.BorderColor(s.Palette.Border),
		s.Background(s.Palette.Surface), s.Cursor(s.CursorPointer), s.Hover(s.BorderColor(s.Palette.BorderStrong)))
	themeCardChosen = s.BorderColor(s.Palette.Accent)
	themeSample     = s.Of(s.Gap(6), s.Padding(8), s.Radius(6), s.Font(terminalFonts), s.FontSize(12))
	themeDot        = s.Of(s.Width(12), s.Height(12), s.Radius(3))
	themeName       = s.Of(s.FontSize(12), s.SingleLine(true), s.Padding(0, 2))
	previewStyle    = s.Of(s.Padding(10, 14), s.Radius(10), s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Overflow(s.Clip))
)

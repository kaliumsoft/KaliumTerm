package native

import (
	"cmp"
	"slices"
	"strings"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
	"kaliumterm/internal/vt5250"
)

// watchMacro shows what t's 5250 macro recorder and player do in this window.
func (a *nativeApp) watchMacro(t *tab) {
	midrange, ok := t.s.input.(*vt5250.Terminal)
	if !ok {
		return
	}
	midrange.OnMacro(func() {
		go a.update(func() { t.macro.Set(midrange.State()) })
	})
	midrange.OnEvent(func(event vt5250.Event) {
		go a.update(func() { a.screenEvent(t, midrange, event) })
	})
	t.macro.Set(midrange.State())
}

// recordBlocked says why a macro cannot be recorded or played now, or "".
func recordBlocked(t *tab, state vt5250.MacroState) string {
	switch {
	case t.closed.Peek():
		return i18n.T("The session has ended; reconnect to use macros")
	case state.Recording:
		return i18n.T("A macro is being recorded; stop it first")
	case state.Playing != "":
		return i18n.T("A macro is playing")
	}
	return ""
}

// macroMenu adds the Macros submenu of a 5250 session.
func (a *nativeApp) macroMenu(m *ui.Menu, t *tab, midrange *vt5250.Terminal) {
	m.Submenu(i18n.T("Macros"), func(m *ui.Menu) {
		state := midrange.State()
		blocked := recordBlocked(t, state)
		item := func(label, reason string, run func()) {
			entry := m.Item(label).Disabled(reason != "").OnClick(run)
			if reason != "" {
				entry.Tooltip(reason)
			}
		}
		if state.Recording {
			item(i18n.T("Stop recording and save…"), "", func() { a.savingMacro.Set(t) })
			item(i18n.T("Discard recording"), "", func() { a.discardRecording(midrange) })
		} else {
			item(i18n.T("Record macro"), blocked, func() {
				midrange.Record()
				a.show(t.id)
			})
		}
		if state.Playing != "" {
			item(i18n.T("Cancel macro"), "", func() { midrange.CancelPlay() })
		}
		m.Separator()
		names := a.w.macroNames()
		if len(names) == 0 {
			item(i18n.T("Play"), i18n.T("No macros are saved yet; record one first"), nil)
		}
		for _, name := range names {
			item(i18n.T("Play %s", plainText(name)), blocked, func() {
				midrange.Play(name)
				a.show(t.id)
			})
		}
		m.Separator()
		m.Item(i18n.T("Macros and key bindings…")).OnClick(func() {
			a.openSettings()
			a.settings.section.Set("5250")
		})
	})
}

func (a *nativeApp) discardRecording(midrange *vt5250.Terminal) {
	a.ask(&confirmRequest{title: i18n.T("Discard the recording?"), message: i18n.T("The recorded steps are lost."),
		ok: i18n.T("Discard"), destructive: true, onOK: midrange.StopRecording})
}

// macroBar shows a recording, a playback's progress, or why it stopped.
func (a *nativeApp) macroBar(t *tab, midrange *vt5250.Terminal) {
	ui.Show(func() bool { return t.macro.Get() != vt5250.MacroState{} }, func() {
		ui.Row().Style(noticeStyle, s.NoShrink(true)).Label(i18n.T("Macro")).Children(func() {
			ui.Text(func() string {
				state := t.macro.Get()
				switch {
				case state.Playing != "":
					return i18n.T("Playing %s: step %d of %d", plainText(state.Playing), state.Step, state.Total)
				case state.Recording:
					return strings.TrimSuffix(i18n.T("Recording a macro. %s", state.Message), " ")
				}
				return plainText(state.Message)
			}).Style(s.Grow(1), s.MinWidth(0))
			button := func(label string, run func()) {
				ui.Button(label).Style(s.TextColor(s.Palette.Text)).OnClick(func() {
					a.show(t.id)
					run()
				})
			}
			ui.Show(func() bool { return t.macro.Get().Recording }, func() {
				button(i18n.T("Stop and save…"), func() { a.savingMacro.Set(t) })
				button(i18n.T("Discard"), func() { a.discardRecording(midrange) })
			})
			ui.Show(func() bool { return t.macro.Get().Playing != "" }, func() {
				button(i18n.T("Cancel macro"), func() { midrange.CancelPlay() })
			})
			ui.Show(func() bool { state := t.macro.Get(); return !state.Recording && state.Playing == "" }, func() {
				button(i18n.T("Dismiss"), midrange.Dismiss)
			})
		})
	})
}

// macroDialog names a recording. Cancel keeps recording.
func (a *nativeApp) macroDialog() {
	ui.DialogFor(a.savingMacro, func(t *tab, panel ui.Element) {
		panel.Label(i18n.T("Save macro")).Style(s.Width(420), s.Gap(12))
		name, problem := ui.NewSignal(""), ui.NewSignal("")
		midrange, ok := t.s.input.(*vt5250.Terminal)
		save := func() {
			if !ok {
				return
			}
			if err := a.w.saveMacro(strings.TrimSpace(name.Peek()), midrange.Recorded()); err != nil {
				problem.Set(err.Error())
				return
			}
			midrange.StopRecording()
			a.settings.midrange.version.Update(func(v int) int { return v + 1 })
			a.savingMacro.Set(nil)
		}
		ui.Text(i18n.T("Save macro")).Style(titleStyle)
		ui.TextInput(name).Placeholder(i18n.T("Sign on")).OnSubmit(save).Label(i18n.T("Macro name")).Focus()
		ui.Text(i18n.T("Text typed into hidden fields is not saved.")).Style(mutedText)
		ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem).Role(ui.RoleAlert).Style(errorText) })
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { a.savingMacro.Set(nil) })
			ui.PrimaryButton(i18n.T("Save")).OnClick(save)
		})
	})
}

// midrangeSettingsState is what the 5250 settings are asking about.
type midrangeSettingsState struct {
	version  *ui.Signal[int]     // changes after each save
	capture  *ui.Signal[string]  // the binding waiting for its key
	conflict *ui.Signal[keyTake] // a captured key that is bound already
	renaming *ui.Signal[string]  // the macro being renamed
	deleting *ui.Signal[string]  // the macro to delete, once confirmed
	reset    *ui.Signal[bool]    // asking before resetting the keys
	refusal  *ui.Signal[string]
}

type keyTake struct{ key, binding, from string }

func newMidrangeSettingsState() *midrangeSettingsState {
	return &midrangeSettingsState{version: ui.NewSignal(0), capture: ui.NewSignal(""), conflict: ui.NewSignal(keyTake{}),
		renaming: ui.NewSignal(""), deleting: ui.NewSignal(""), reset: ui.NewSignal(false), refusal: ui.NewSignal("")}
}

// saveMidrange runs a change of the macros or keys, and shows the result.
func (a *nativeApp) saveMidrange(change func() error) {
	err := change()
	if err != nil {
		a.settings.problem.Set(err.Error())
	} else {
		a.settings.problem.Set("")
	}
	a.data.Set(a.w.snapshot()) // hosts may name a renamed macro
	a.redraw5250()
	a.settings.midrange.version.Update(func(v int) int { return v + 1 })
}

func bindingLabel(binding string) string {
	if name, ok := strings.CutPrefix(binding, vt5250.MacroBinding); ok {
		return i18n.T("macro %s", plainText(name))
	}
	for _, action := range vt5250.Actions() {
		if action.Name == binding {
			return action.Title()
		}
	}
	return binding
}

// captured binds the key pressed to the binding that waits for one.
func (a *nativeApp) captured(event ui.KeyEvent) {
	st := a.settings.midrange
	binding := st.capture.Peek()
	name, refusal := keyName(event.Mods, event.Key)
	if refusal != "" {
		st.refusal.Set(refusal)
		return
	}
	st.capture.Set("")
	st.refusal.Set("")
	_, keys, _ := a.w.tn5250Data()
	if from := keys[name]; from != "" && from != binding {
		st.conflict.Set(keyTake{name, binding, from})
		return
	}
	a.saveMidrange(func() error { return a.w.bindKey(name, binding) })
}

// bindingRow is an action or macro with its keys.
func (a *nativeApp) bindingRow(title, binding string, keys []string, more func()) {
	st := a.settings.midrange
	ui.Row().Style(settingRowStyle, s.Wrap(true), s.GapY(6)).Label(title).Children(func() {
		ui.Text(title).Style(settingText)
		for _, key := range keys {
			ui.Button(key + " ×").Label(i18n.T("Remove %s from %s", key, title)).Tooltip(i18n.T("Remove this key")).
				OnClick(func() { a.saveMidrange(func() error { return a.w.bindKey(key, "") }) })
		}
		ui.Show(func() bool { return st.capture.Get() == binding }, func() {
			capture := ui.Button(i18n.T("Press a key…")).Label(i18n.T("Press a key for %s", title))
			capture.OnKey(func(event ui.KeyEvent) bool {
				if event.Key == ui.KeyUnknown {
					return false // a modifier on its own
				}
				a.captured(event)
				return true
			})
			capture.Focus()
			ui.Button(i18n.T("Cancel")).OnClick(func() { st.capture.Set(""); st.refusal.Set("") })
		}, func() {
			ui.Button(i18n.T("Add key…")).Label(i18n.T("Add a key to %s", title)).OnClick(func() {
				st.refusal.Set("")
				st.conflict.Set(keyTake{})
				st.capture.Set(binding)
			})
		})
		if more != nil {
			more()
		}
	})
	ui.Show(func() bool { return st.capture.Get() == binding && st.refusal.Get() != "" }, func() {
		ui.Text(st.refusal).Role(ui.RoleAlert).Style(errorText)
	})
	ui.Show(func() bool { return st.conflict.Get().binding == binding }, func() {
		ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
			ui.Text(func() string {
				take := st.conflict.Get()
				return i18n.T("%s is bound to %s.", take.key, bindingLabel(take.from))
			}).Role(ui.RoleAlert).Style(errorText, s.Grow(1), s.MinWidth(0))
			ui.Button(i18n.T("Move it here")).OnClick(func() {
				take := st.conflict.Peek()
				st.conflict.Set(keyTake{})
				a.saveMidrange(func() error { return a.w.bindKey(take.key, take.binding) })
			})
			ui.Button(i18n.T("Keep")).OnClick(func() { st.conflict.Set(keyTake{}) })
		})
	})
}

// midrangeSettings is the 5250 section: the macros and the key bindings.
func (a *nativeApp) midrangeSettings() {
	st := a.settings.midrange
	ui.DynamicOn(st.version.Get, func(int) {
		saved, keys, err := a.w.tn5250Data()
		bound := map[string][]string{}
		for key, binding := range keys {
			bound[binding] = append(bound[binding], key)
		}
		for _, list := range bound {
			slices.Sort(list)
		}
		if err != nil {
			ui.Text(err.Error()).Role(ui.RoleAlert).Style(errorText)
		}
		a.screenSettings(saved.View)
		settingsHeading(i18n.T("5250 macros"))
		if len(saved.Macros) == 0 {
			ui.Text(i18n.T("None yet. In a 5250 session's tab menu, choose Macros, then Record macro.")).Style(mutedText)
		}
		for _, macro := range saved.Macros {
			name := macro.Name
			binding := vt5250.MacroBinding + name
			title := plainText(name)
			a.bindingRow(title, binding, bound[binding], func() {
				ui.Button(i18n.T("Rename…")).Label(i18n.T("Rename %s", title)).OnClick(func() { st.renaming.Set(name) })
				ui.Button(i18n.T("Delete…")).Label(i18n.T("Delete %s", title)).OnClick(func() { st.deleting.Set(name) })
			})
			ui.Show(func() bool { return st.renaming.Get() == name }, func() {
				to := ui.NewSignal(name)
				rename := func() {
					next := cmp.Or(strings.TrimSpace(to.Peek()), name)
					st.renaming.Set("")
					if next != name {
						a.saveMidrange(func() error { return a.w.renameMacro(name, next) })
					}
				}
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.TextInput(to).OnSubmit(rename).Label(i18n.T("New name of %s", title)).Style(s.Grow(1))
					ui.Button(i18n.T("Save name")).OnClick(rename)
					ui.Button(i18n.T("Cancel")).OnClick(func() { st.renaming.Set("") })
				})
			})
			ui.Show(func() bool { return st.deleting.Get() == name }, func() {
				ui.Row().Style(s.Gap(8), s.Align(s.Center)).Children(func() {
					ui.Text(i18n.T("Delete this macro? Its key bindings and on-connect settings go too. This cannot be undone.")).
						Role(ui.RoleAlert).Style(errorText, s.Grow(1), s.MinWidth(0))
					ui.Button(i18n.T("Delete")).Label(i18n.T("Confirm delete %s", title)).OnClick(func() {
						st.deleting.Set("")
						a.saveMidrange(func() error { return a.w.renameMacro(name, "") })
					})
					ui.Button(i18n.T("Cancel")).OnClick(func() { st.deleting.Set("") })
				})
			})
		}
		settingsHeading(i18n.T("5250 keys"))
		ui.Text(i18n.T("Press a key to bind it. The prefix key, then a letter, does what Alt and the letter do.")).Style(mutedText)
		for _, action := range vt5250.Actions() {
			a.bindingRow(action.Title(), action.Name, bound[action.Name], nil)
		}
		ui.Show(st.reset.Get, func() {
			ui.Row().Style(s.Gap(8), s.Align(s.Center), s.Padding(8, 0)).Children(func() {
				ui.Text(i18n.T("Reset every key to its default? Your bindings, of macros too, are removed.")).Style(errorText, s.Grow(1), s.MinWidth(0))
				ui.Button(i18n.T("Reset")).Label(i18n.T("Confirm reset")).OnClick(func() {
					st.reset.Set(false)
					a.saveMidrange(a.w.resetKeys)
				})
				ui.Button(i18n.T("Cancel")).OnClick(func() { st.reset.Set(false) })
			})
		}, func() {
			ui.Button(i18n.T("Reset to defaults…")).OnClick(func() { st.reset.Set(true) })
		})
	})
}

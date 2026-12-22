package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// tab is a session shown in the native window, with the terminal that
// shows its output. Its fields belong to the main thread.
type tab struct {
	id               string
	info             sessionInfo
	title            *ui.Signal[string]
	s                *session
	term             *terminal.Terminal
	conn             *sessionConn
	prefs            terminalPrefs
	override         *ui.Signal[*Settings]
	skipConfirm      bool
	closed           *ui.Signal[bool]
	command          *ui.Signal[string]
	sending          *ui.Signal[bool]
	findOpen         *ui.Signal[bool]
	autoCloseSeconds *ui.Signal[int]
	autoCloseTimer   *time.Timer
	connecting       *ui.Signal[bool]
	retrying         *ui.Signal[bool]
	stopRetry        context.CancelFunc
	// A duplicate opened in its own window gets a tab when it docks.
	openedInNewWindow bool
	undocked          *ui.Signal[bool]
	window            *mygo.Window
	frame             *windowFrame
	// remaking is set while a new terminal waits to take over from term.
	remaking bool
}

type layoutKey struct {
	active, split, orientation string
	version                    int
}

// nativeApp is the state of the native window, which the view shows.
type nativeApp struct {
	w       *workspace
	win     *mygo.Window
	frame   *windowFrame
	ctx     *ui.Context
	loadErr error

	tabs        *ui.Signal[[]*tab]
	active      *ui.Signal[string]
	focused     string // pane last typed in; commands and shortcuts act on it
	split       *ui.Signal[string]
	orientation *ui.Signal[string]
	ratio       *ui.Signal[float32]
	version     *ui.Signal[int]
	data        *ui.Signal[Data]
	notice      *ui.Signal[string]
	prefs       terminalPrefs

	sessionsOpen *ui.Signal[bool]
	aboutOpen    *ui.Signal[bool]
	// splitOpen shows the split dialog for splitReq; splitConnecting is set
	// while a new session for it is being opened.
	splitOpen       *ui.Signal[bool]
	splitReq        *splitRequest
	splitConnecting bool
	// settingsSaved is the last settings save; the next waits for it, so saves land in order.
	settingsSaved chan struct{}
	renaming      *ui.Signal[*tab]
	closing       *ui.Signal[*tab]
	quitOK        bool // the user confirmed quitting with sessions running
	confirming    *ui.Signal[*confirmRequest]
	editing       *ui.Signal[*editorRequest]
	files         []*filesWindow
	hostKey       *ui.Signal[*hostKeyRequest]
	// scanKeys scans the keys of a host a connection did not trust.
	scanKeys func(context.Context, hostKeyProblem, sessionOptions) ([]scannedHostKey, error)
	// resolveSSHTargets resolves the hosts a session's `ssh -G` arguments
	// connect to (nil uses the system ssh).
	resolveSSHTargets func(context.Context, []string) []hostPort
	connect           *connectForm
	library           *libraryState
	settings          *settingsState
	sftp              *sftpPicker
	home              *homeState
}

// confirmRequest asks the user to confirm an action.
type confirmRequest struct {
	title, message, ok string
	destructive        bool
	onOK, onCancel     func()
}

func newNativeApp(w *workspace, loadErr error) *nativeApp {
	data := w.snapshot()
	a := &nativeApp{
		w: w, loadErr: loadErr,
		tabs:         ui.NewSignalFunc([]*tab(nil), nil),
		active:       ui.NewSignal(""),
		split:        ui.NewSignal(""),
		orientation:  ui.NewSignal("horizontal"),
		ratio:        ui.NewSignal[float32](50),
		version:      ui.NewSignal(0),
		data:         ui.NewSignalFunc(data, nil),
		notice:       ui.NewSignal(""),
		prefs:        terminalPrefsOf(data.Settings),
		sessionsOpen: ui.NewSignal(false),
		aboutOpen:    ui.NewSignal(false),
		splitOpen:    ui.NewSignal(false),
		renaming:     ui.NewSignal[*tab](nil),
		closing:      ui.NewSignal[*tab](nil),
		confirming:   ui.NewSignal[*confirmRequest](nil),
		editing:      ui.NewSignal[*editorRequest](nil),
		hostKey:      ui.NewSignal[*hostKeyRequest](nil),
		scanKeys:     w.scanForProblem,
	}
	a.connect = newConnectForm()
	a.home = newHomeState(w.hostSystemsSaved())
	a.library = newLibraryState()
	a.settings = newSettingsState()
	a.sftp = newSFTPPicker()
	a.frame = newWindowFrame(func() *mygo.Window { return a.win })
	if loadErr != nil {
		a.notice.Set("The terminal library could not be loaded: " + loadErr.Error())
	}
	return a
}

// runNative shows the native window until the app quits, then stops the
// sessions.
func runNative(w *workspace, shutdown func()) error {
	loadErr := terminal.Load()
	a := newNativeApp(w, loadErr)
	mygo.App.WhenReady(func() {
		mygo.App.SetMenu(a.menu())
		a.win = mygo.NewWindow(framed(mygo.WindowOptions{
			Title: "KyroTerm", Width: 1180, Height: 760, MinWidth: 640, MinHeight: 420,
			Content: ui.View(a.view),
		}))
		a.frame.track(a.win)
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if a.quitBlocked(e.SessionEnding) {
				e.PreventDefault()
			}
		})
		a.win.OnClose(func(e *mygo.CloseEvent) {
			if a.quitBlocked(false) {
				e.PreventDefault()
			}
		})
		go checkUpdate(w.ctx, a.win, a.w.store, false)
		if loadErr != nil {
			go mygo.Dialog.Error("KyroTerm could not load its terminal", loadErr.Error()+"\n\nPut ghostty-vt.dll next to the executable, or connect to the internet once so that it can be downloaded.")
		}
	})
	err := mygo.App.Run()
	if saved := a.settingsSaved; saved != nil {
		select {
		case <-saved:
		case <-time.After(5 * time.Second):
		}
	}
	shutdown()
	return err
}

// reportStartupError shows err in a message box, for a GUI executable
// that has no console.
func reportStartupError(title string, err error) {
	mygo.App.WhenReady(func() {
		mygo.Dialog.Error(title, err.Error())
		mygo.App.Quit()
	})
	_ = mygo.App.Run()
}

// update runs fn on the main thread with the window's signals.
func (a *nativeApp) update(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
	} else if a.ctx != nil {
		a.ctx.Post(fn)
	}
}

func (a *nativeApp) post(fn func()) {
	if a.ctx != nil {
		a.ctx.Post(fn)
	}
}

func (a *nativeApp) menu() *mygo.Menu {
	run := func(fn func()) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) { a.update(fn) }
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: "File", Submenu: []*mygo.MenuItem{
			{Label: "New local shell", Accelerator: "CmdOrCtrl+Shift+T", Click: run(func() { a.newLocalShell() })},
			{Label: "Connect…", Accelerator: "CmdOrCtrl+Shift+N", Click: run(a.openConnect)},
			{Label: "Library", Accelerator: "CmdOrCtrl+Shift+L", Click: run(a.openLibrary)},
			{Label: "Settings…", Accelerator: "CmdOrCtrl+,", Click: run(a.openSettings)},
			{Label: "Sessions", Click: run(func() { a.sessionsOpen.Set(true) })},
			mygo.Separator(),
			{Label: "Close tab", Accelerator: "CmdOrCtrl+Shift+W", Click: run(func() {
				if t := a.target(); t != nil {
					a.requestClose(t)
				}
			})},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: "Help", Submenu: []*mygo.MenuItem{
			{Label: "About KyroTerm", Click: run(func() { a.aboutOpen.Set(true) })},
		}},
		{Label: "View", Submenu: []*mygo.MenuItem{
			{Label: "Split side by side", Click: run(func() { a.splitActive("horizontal") })},
			{Label: "Split top and bottom", Click: run(func() { a.splitActive("vertical") })},
			{Label: "Show one pane", Click: run(func() {
				if t := a.target(); t != nil {
					a.show(t.id)
				}
			})},
		}},
	})
}

// Tabs and sessions.

// target is the session commands act on: the pane last typed in while it is
// still shown, else the active one.
func (a *nativeApp) target() *tab {
	if a.focused != "" && (a.focused == a.active.Peek() || a.focused == a.split.Peek()) {
		if t := a.tab(a.focused); t != nil {
			return t
		}
	}
	return a.tab(a.active.Peek())
}

func (a *nativeApp) tab(id string) *tab {
	for _, t := range a.tabs.Peek() {
		if t.id == id {
			return t
		}
	}
	return nil
}

func (a *nativeApp) report(err error) {
	if err != nil {
		a.notice.Set(err.Error())
	}
}

// start creates a session off the main thread, then shows it; done gets
// the error, or nil.
func (a *nativeApp) start(options sessionOptions, done func(info sessionInfo, err error)) {
	a.startWithSettings(options, nil, done)
}

func (a *nativeApp) startWithSettings(options sessionOptions, override *Settings, done func(sessionInfo, error)) {
	a.markUsed(options.HostID)
	go func() {
		info, err := a.w.createSession(options)
		a.post(func() {
			if err == nil {
				a.registerWithSettings(info, override)
				a.notice.Set("")
			}
			done(info, err)
		})
	}()
}

func (a *nativeApp) newLocalShell() {
	a.start(sessionOptions{}, func(info sessionInfo, err error) {
		if err != nil {
			a.report(err)
			return
		}
		a.show(info.ID)
	})
}

func (a *nativeApp) duplicateSession(t *tab, newWindow bool) {
	a.startWithSettings(t.s.reconnect, t.override.Peek(), func(info sessionInfo, err error) {
		if err != nil {
			a.report(err)
			return
		}
		if newWindow {
			duplicate := a.tab(info.ID)
			duplicate.openedInNewWindow = true
			a.undock(duplicate)
			return
		}
		a.show(info.ID)
	})
}

// registerWithSettings adds a tab for a session that the workspace created.
func (a *nativeApp) registerWithSettings(info sessionInfo, override *Settings) *tab {
	if t := a.tab(info.ID); t != nil {
		return t
	}
	sess := a.w.lookup(info.ID)
	if sess == nil {
		return nil
	}
	t := &tab{id: info.ID, info: info, title: ui.NewSignal(info.Title), s: sess, skipConfirm: info.SkipCloseConfirm,
		closed: ui.NewSignal(false), command: ui.NewSignal(""), sending: ui.NewSignal(false), findOpen: ui.NewSignal(false), undocked: ui.NewSignal(false)}
	t.autoCloseSeconds = ui.NewSignal(0)
	t.connecting = ui.NewSignal(false)
	t.retrying = ui.NewSignal(false)
	t.override = ui.NewSignal(override)
	a.attachTerminal(t, a.tabPrefs(t))
	a.detectSystem(sess)
	a.tabs.Set(append(slices.Clone(a.tabs.Peek()), t))
	a.watchSession(t)
	return t
}

func (a *nativeApp) watchSession(t *tab) {
	sess := t.s
	if sess.done == nil {
		return
	}
	waiting := false
	if sess.firstOutput != nil {
		select {
		case <-sess.firstOutput:
		case <-sess.done:
		default:
			waiting = true
		}
	}
	t.connecting.Set(waiting)
	go func() {
		if waiting {
			select {
			case <-sess.firstOutput:
				a.post(func() {
					if t.s == sess {
						t.connecting.Set(false)
					}
				})
			case <-sess.done:
			}
		}
		<-sess.done
		a.post(func() {
			// The session's log entry is saved now; show it.
			a.data.Set(a.w.snapshot())
			if a.tab(t.id) != t {
				return
			}
			t.connecting.Set(false)
			t.closed.Set(true)
			if sess.interrupted {
				a.retryConnection(t)
				return
			}
			a.checkHostKey(t)
			a.updateAutoClose(t, time.Now().Add(15*time.Second))
		})
	}()
}

// attachTerminal makes the terminal showing t's session.
func (a *nativeApp) attachTerminal(t *tab, prefs terminalPrefs) {
	t.prefs = prefs
	if a.loadErr != nil {
		return
	}
	conn := t.s.attach()
	term, err := terminal.New(t.terminalOptions(prefs, conn))
	if err != nil {
		_ = conn.Close() // no terminal will read it
		a.report(fmt.Errorf("terminal for %s: %w", t.title.Peek(), err))
		return
	}
	t.conn, t.term = conn, term
}

// terminalOptions are the options of a terminal of the window. Its links
// follow the settings as they are when clicked, so that turning link
// opening on or off needs no new terminal.
func (t *tab) terminalOptions(prefs terminalPrefs, conn io.ReadWriteCloser) terminal.Options {
	options := prefs.options(conn)
	options.OpenLink = func(link string) bool { return !t.prefs.OpenLinks || keepNonWebLink(link) }
	return options
}

// remake makes t's terminal again with prefs that only a new terminal takes,
// showing what the old one showed. The new terminal reads nothing until
// the old one's snapshot is fed to it, and the old one keeps the session
// if the new one cannot be made.
func (a *nativeApp) remake(t *tab, prefs terminalPrefs) {
	if t.term == nil {
		t.prefs = prefs
		return
	}
	gate := newGatedConn(t.conn)
	term, err := terminal.New(t.terminalOptions(prefs, gate))
	if err != nil {
		a.report(fmt.Errorf("terminal for %s: %w", t.title.Peek(), err))
		return
	}
	old := t.term
	next := t.conn.handoff()
	gate.retarget(next)
	t.conn, t.remaking = next, true
	go func() {
		// The old terminal is done once it showed all it read.
		select {
		case <-old.Done():
		case <-time.After(2 * time.Second):
		}
		a.post(func() {
			if t.conn != next || !slices.Contains(a.tabs.Peek(), t) {
				_ = term.Close()
				return
			}
			t.remaking = false
			cols, rows := old.Size()
			term.Resize(cols, rows)
			term.Feed(old.Snapshot())
			gate.release()
			t.term, t.prefs = term, prefs
			_ = old.Close()
			a.version.Update(func(v int) int { return v + 1 })
			if wanted := a.tabPrefs(t); t.prefs != wanted {
				a.applyTab(t, wanted)
			}
		})
	}()
}

func (a *nativeApp) tabPrefs(t *tab) terminalPrefs {
	if local := t.override.Peek(); local != nil {
		return terminalPrefsOf(*local)
	}
	return a.prefs
}

// applyPrefs shows every terminal with the settings.
func (a *nativeApp) applyPrefs(prefs terminalPrefs) {
	a.prefs = prefs
	for _, t := range a.tabs.Peek() {
		if t.override.Peek() == nil {
			a.applyTab(t, prefs)
		}
	}
}

// applyTab shows t's terminal with the settings; one being made again
// takes them once made.
func (a *nativeApp) applyTab(t *tab, prefs terminalPrefs) {
	if t.term == nil {
		t.prefs = prefs
		return
	}
	if t.remaking {
		return
	}
	if !t.prefs.madeWith(prefs) {
		a.remake(t, prefs)
		return
	}
	t.term.SetFont(prefs.font())
	t.term.SetTheme(prefs.theme(), nil)
	t.term.SetCopyOnSelect(prefs.copyOnSelect())
	t.prefs = prefs
}

func (a *nativeApp) show(id string) {
	if t := a.tab(id); t != nil && t.undocked.Peek() && t.openedInNewWindow {
		if t.window != nil {
			t.window.Focus()
		}
		return
	}
	a.active.Set(id)
	a.split.Set("")
}

func (a *nativeApp) visibleTabs() []*tab {
	var visible []*tab
	for _, t := range a.tabs.Get() {
		if !t.undocked.Get() || !t.openedInNewWindow {
			visible = append(visible, t)
		}
	}
	return visible
}

// requestClose closes t, asking first while its session runs.
func (a *nativeApp) requestClose(t *tab) {
	if t.closed.Peek() || t.skipConfirm {
		a.closeTab(t)
		return
	}
	a.closing.Set(t)
}

// quitBlocked asks before quitting with running sessions, as closing one tab
// does, and reports whether the quit must wait for the answer.
func (a *nativeApp) quitBlocked(sessionEnding bool) bool {
	if a.quitOK || sessionEnding {
		return false
	}
	message := "Sessions are still running. Quitting ends them."
	if slices.ContainsFunc(a.files, func(v *filesWindow) bool { return v.busy.Peek() }) {
		message = "Files are still being transferred. Quitting stops the transfers and ends all sessions."
	} else if !slices.ContainsFunc(a.tabs.Peek(), func(t *tab) bool { return !t.closed.Peek() && !t.skipConfirm }) {
		return false
	}
	a.ask(&confirmRequest{title: "Quit KyroTerm?", message: message, ok: "Quit", destructive: true,
		onOK: func() { a.quitOK = true; mygo.App.Quit() }})
	return true
}

func (a *nativeApp) closeTab(t *tab) {
	if a.renaming.Peek() == t {
		a.renaming.Set(nil)
	}
	if a.settings.target.Peek() == t {
		a.closeSettings()
		a.settings.target.Set(nil)
	}
	a.cancelAutoClose(t)
	t.stopReconnecting()
	a.dock(t)
	_ = a.w.closeSession(t.info.ID)
	t.detachTerminal()
	tabs := slices.DeleteFunc(slices.Clone(a.tabs.Peek()), func(other *tab) bool { return other == t })
	a.tabs.Set(tabs)
	if a.split.Peek() == t.id {
		a.split.Set("")
	}
	if a.active.Peek() == t.id {
		next := a.split.Peek()
		if visible := a.visibleTabs(); next == "" && len(visible) > 0 {
			next = visible[0].id
		}
		a.active.Set(next)
		a.split.Set("")
	}
}

func (t *tab) detachTerminal() {
	if t.term != nil {
		_ = t.term.Close()
	}
	if t.conn != nil {
		_ = t.conn.Close()
	}
	t.term, t.conn, t.remaking = nil, nil, false
}

func (a *nativeApp) updateAutoClose(t *tab, deadline time.Time) {
	remaining := time.Until(deadline)
	if remaining <= 0 {
		a.closeTab(t)
		return
	}
	seconds := int((remaining + time.Second - 1) / time.Second)
	t.autoCloseSeconds.Set(seconds)
	t.autoCloseTimer = time.AfterFunc(remaining-time.Duration(seconds-1)*time.Second, func() {
		a.post(func() {
			if t.autoCloseTimer != nil {
				a.updateAutoClose(t, deadline)
			}
		})
	})
}

func (a *nativeApp) cancelAutoClose(t *tab) {
	if t.autoCloseTimer != nil {
		t.autoCloseTimer.Stop()
		t.autoCloseTimer = nil
		t.autoCloseSeconds.Set(0)
	}
}

func (a *nativeApp) reconnect(t *tab, failed func()) {
	if t.stopRetry != nil {
		failed()
		return
	}
	a.cancelAutoClose(t)
	id := t.info.ID
	go func() {
		info, err := a.w.reconnectSession(a.w.ctx, id)
		a.post(func() {
			if a.tab(t.id) != t || t.info.ID != id { // closed, or reconnected already
				if err == nil {
					_ = a.w.closeSession(info.ID)
				}
				return
			}
			if err != nil {
				a.report(err)
				failed()
				return
			}
			a.replaceSession(t, info)
			if t.id != a.active.Peek() && t.id != a.split.Peek() {
				a.show(t.id)
			}
		})
	}()
}

// replaceSession shows the new session info in t, in place of its ended one,
// so that t keeps its tab, pane and window.
func (a *nativeApp) replaceSession(t *tab, info sessionInfo) {
	sess := a.w.lookup(info.ID)
	_ = a.w.closeSession(t.info.ID)
	t.detachTerminal()
	if t.title.Peek() == t.info.Title {
		t.title.Set(info.Title)
	}
	t.info, t.s, t.skipConfirm = info, sess, info.SkipCloseConfirm
	t.closed.Set(false)
	a.attachTerminal(t, a.tabPrefs(t))
	a.version.Update(func(v int) int { return v + 1 })
	a.detectSystem(sess)
	a.watchSession(t)
}

const reconnectPause = 2 * time.Second

func (t *tab) stopReconnecting() {
	if t.stopRetry != nil {
		t.stopRetry()
		t.stopRetry = nil
		t.retrying.Set(false)
	}
}

func (a *nativeApp) retryConnection(t *tab) {
	ctx, cancel := context.WithCancel(a.w.ctx)
	t.stopRetry = cancel
	t.retrying.Set(true)
	id := t.info.ID
	go func() {
		for {
			select {
			case <-ctx.Done():
				return
			case <-time.After(reconnectPause):
			}
			info, err := a.w.reconnectSession(ctx, id)
			if err != nil {
				continue
			}
			a.post(func() {
				if ctx.Err() != nil {
					_ = a.w.closeSession(info.ID)
					return
				}
				t.stopReconnecting()
				a.replaceSession(t, info)
			})
			return
		}
	}()
}

// hostOf returns the saved host a session was opened from, if any.
func (a *nativeApp) hostOf(t *tab) string {
	request := t.s.reconnect
	if request.HostID != "" {
		return request.HostID
	}
	if request.RuleID != "" {
		for _, rule := range a.w.snapshot().Rules {
			if rule.ID == request.RuleID {
				return rule.HostID
			}
		}
	}
	return ""
}

// rememberSkipClose saves "don't ask again" on the session's saved host, or
// in the settings for local, serial and quick connections.
func (a *nativeApp) rememberSkipClose(t *tab) error {
	hostID := a.hostOf(t)
	var data Data
	var err error
	if hostID != "" {
		hosts := a.w.snapshot().Hosts // no store after a load error: no hosts
		i := slices.IndexFunc(hosts, func(h Host) bool { return h.ID == hostID })
		if i < 0 {
			return fmt.Errorf("saved host not found")
		}
		host := hosts[i]
		host.SkipCloseConfirm = true
		raw, _ := json.Marshal(host)
		data, err = a.w.saveCollection("hosts", raw)
	} else {
		settings := a.w.snapshot().Settings
		settings.SkipCloseConfirm = true
		raw, _ := json.Marshal(settings)
		data, err = a.w.saveCollection("settings", raw)
	}
	if err != nil {
		return err
	}
	a.data.Set(data)
	for _, other := range a.tabs.Peek() {
		if a.hostOf(other) == hostID {
			other.skipConfirm = true
		}
	}
	return nil
}

// sendCommand sends a non-interactive session's command line.
func (a *nativeApp) sendCommand(t *tab) {
	command := t.command.Peek()
	t.sending.Set(true)
	data := encodeInput(t.info.Latin1, []byte(command+"\n"))
	go func() {
		err := t.s.writeInput(data)
		a.post(func() {
			t.sending.Set(false)
			if err != nil {
				a.report(err)
				return
			}
			if t.command.Peek() == command {
				t.command.Set("")
			}
		})
	}()
}

// writeText types text into a session, as a snippet run in it.
func (a *nativeApp) writeText(t *tab, text string) error {
	return t.s.writeInput(encodeInput(t.info.Latin1, []byte(text)))
}

// The view.

func (a *nativeApp) view() {
	a.ctx = ui.Current()
	c := a.ctx
	a.applyChrome(c)
	ui.Watch(func() terminalPrefs { return terminalPrefsOf(a.data.Get().Settings) }, func(prefs, _ terminalPrefs) {
		a.applyPrefs(prefs)
	})
	ui.Watch(a.ratio.Get, func(ratio, _ float32) {
		if ratio < 20 {
			a.ratio.Set(20)
		} else if ratio > 80 {
			a.ratio.Set(80)
		}
	})
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		a.header()
		ui.Show(func() bool { return a.notice.Get() != "" }, func() {
			ui.Row().Style(noticeStyle).Label("Notice").Children(func() {
				ui.Text(a.notice).Style(s.Grow(1))
				ui.Button("Dismiss").Style(s.TextColor(s.Palette.Text)).OnClick(func() { a.notice.Set("") })
			})
		})
		ui.Box().Style(workspaceStyle).Children(func() {
			ui.DynamicOn(func() layoutKey {
				return layoutKey{a.active.Get(), a.split.Get(), a.orientation.Get(), a.version.Get()}
			}, a.layout)
		})
	})
	a.sessionsDialog()
	a.aboutDialog()
	a.connectDialog()
	a.splitDialog()
	a.sftpDialog()
	a.libraryDialog()
	a.editorDialog()
	a.renameDialog()
	a.closeDialog()
	a.confirmDialog()
	a.hostKeyDialog(a.hostKey)
}

func (a *nativeApp) header() {
	a.frame.titleBar(func() {
		ui.ButtonBase().Label("Menu").Tooltip("Menu").Style(iconButton).Menu(func(m *ui.Menu) {
			m.Item("New local shell").OnClick(func() { a.newLocalShell() })
			m.Item("Connect…").OnClick(a.openConnect)
			m.Item("Sessions").OnClick(func() { a.sessionsOpen.Set(true) })
			m.Item("Library").OnClick(a.openLibrary)
			m.Item("Settings…").OnClick(a.openSettings)
			m.Item("About KyroTerm").OnClick(func() { a.aboutOpen.Set(true) })
		}).Children(func() { ui.Text("≡").Style(iconGlyph) })
		ui.Button("Library").Style(chipStyle).OnClick(a.openLibrary)
		ui.Button("SFTP").Style(chipStyle).OnClick(a.openSFTP)
		ui.Row().Style(headerDivider)
		ui.Row().Style(tabStripStyle).Label("Sessions").Role(ui.RoleTabList).Children(func() {
			ui.For(a.visibleTabs, func(t *tab) string { return t.id }, a.tabButton)
		})
		ui.ButtonBase().Label("New connection").Tooltip("Open Library").Style(iconButton).
			OnClick(func() { a.library.collection.Set("Hosts"); a.library.filter.Set(""); a.openLibrary() }).Children(func() { ui.Text("+").Style(iconGlyph) })
		ui.Spacer()
		ui.Show(func() bool { return a.tab(a.active.Get()) != nil }, func() {
			ui.ButtonBase().Label("Layout").Tooltip("Split and layout").Style(iconButton).Menu(func(m *ui.Menu) {
				if t := a.tab(a.active.Peek()); t != nil {
					a.layoutItems(m, t)
				}
			}).Children(func() { ui.Text("◫").Style(s.FontSize(18), s.LineHeight(1)) })
		})
	}, func() { a.newLocalShell() })
}

// tabButton is a session's tab, with its close button at its leading edge,
// shown on the active tab and while the pointer is over the tab.
func (a *nativeApp) tabButton(t *tab) {
	current := func() bool { return a.active.Get() == t.id || a.split.Get() == t.id }
	// Styled after Selected, which would otherwise fill the active tab with the accent.
	ui.Row().Group().Role(ui.RoleTab).Label(t.title).Selected(current).
		Style(tabStyle, s.Checked(tabActive)).OnClick(func() { a.show(t.id) }).ContextMenu(a.tabMenu(t)).Children(func() {
		statusDot(t)
		ui.Text(t.title).Style(tabTitle)
		ui.ButtonBase().Label(func() string { return "Close " + t.title.Get() }).Tooltip("Close").Style(tabClose, s.When(current, tabCloseShown)).
			OnClick(func() { a.requestClose(t) }).Children(func() {
			ui.Text("×").Style(s.FontSize(14), s.LineHeight(1))
		})
	})
}

// statusDot is a session's state: green while it runs, grey once it has
// ended. Assistive technology reads the session state.
func statusDot(t *tab) {
	ui.Box().Role(ui.RoleImage).Label(t.sessionState).
		Style(statusDotStyle, s.When(func() bool { return t.sessionState() != "Running" }, s.Background(s.Palette.TextMuted)))
}

func (t *tab) sessionState() string {
	switch {
	case t.retrying.Get():
		return "Reconnecting"
	case t.connecting.Get():
		return "Connecting"
	case t.closed.Get():
		return "Exited"
	}
	return "Running"
}

// tabMenu is a session tab's secondary-click menu.
func (a *nativeApp) tabMenu(t *tab) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		if t.term != nil {
			t.term.EditMenu(m)
			m.Separator()
			m.Item("Find in terminal").OnClick(func() { a.findInTerminal(t) })
			m.Separator()
		}
		m.Item("Rename tab…").OnClick(func() { a.renaming.Set(t) })
		m.Item("Session settings…").OnClick(func() { a.openSettingsFor(t) })
		m.Item("Duplicate session").OnClick(func() { a.duplicateSession(t, false) })
		m.Item("Duplicate in new window").OnClick(func() { a.duplicateSession(t, true) })
		if target, ok := a.sessionFiles(t); ok {
			_, connected := t.s.loggedIn()
			m.Item("Start SFTP").Disabled(!connected).OnClick(func() { a.openFiles(target, t.title.Get()) })
		}
		m.Separator()
		if t.undocked.Peek() {
			m.Item("Dock").OnClick(func() { a.dock(t) })
		} else {
			m.Item("Undock").OnClick(func() { a.undock(t) })
		}
		if t.stopRetry != nil {
			m.Item("Stop reconnecting").OnClick(t.stopReconnecting)
		} else if t.closed.Peek() {
			m.Item("Reconnect").OnClick(func() { a.reconnect(t, func() {}) })
		}
		m.Separator()
		m.Submenu("Layout", func(m *ui.Menu) { a.layoutItems(m, t) })
		m.Separator()
		m.Item("Close").OnClick(func() { a.requestClose(t) })
	}
}

// layoutItems are the layout choices for t, of its pane's Layout button and
// its tab's menu.
func (a *nativeApp) layoutItems(m *ui.Menu, t *tab) {
	m.Item("Split side by side").OnClick(func() { a.active.Set(t.id); a.splitActive("horizontal") })
	m.Item("Split top and bottom").OnClick(func() { a.active.Set(t.id); a.splitActive("vertical") })
	m.Item("Show one pane").OnClick(func() { a.show(t.id) })
}

// undock moves a session to a window of its own. Closing that window docks it again.
//
// A terminal shows in one view at a time, and a view going away clears the
// rows it showed: each window lets go of the terminal before the other
// shows it.
func (a *nativeApp) undock(t *tab) {
	if t.undocked.Peek() {
		return
	}
	t.undocked.Set(true)
	if a.win == nil {
		return
	}
	// Opened once the main window's pane has dropped its terminal view.
	a.post(func() {
		if !t.undocked.Peek() || t.window != nil {
			return
		}
		t.frame = newWindowFrame(func() *mygo.Window { return t.window })
		window := mygo.NewWindow(framed(mygo.WindowOptions{
			Title: t.title.Peek(), Width: 900, Height: 600, MinWidth: 420, MinHeight: 280,
			Content: ui.View(func() { a.undockedView(t) }),
		}))
		t.window = window
		t.frame.track(window)
		window.OnClosed(func() {
			a.update(func() {
				if t.window == window {
					t.window = nil
					a.finishDock(t)
				}
			})
		})
	})
}

// dock brings an undocked session back to the main window, once its own
// window has closed.
func (a *nativeApp) dock(t *tab) {
	if window := t.window; window != nil {
		window.Destroy()
		return
	}
	a.finishDock(t)
}

func (a *nativeApp) finishDock(t *tab) {
	wasHidden := t.undocked.Peek() && t.openedInNewWindow
	t.openedInNewWindow = false
	t.undocked.Set(false)
	if wasHidden && a.active.Peek() == "" && a.tab(t.id) == t {
		a.show(t.id)
	}
}

// undockedView is the window of an undocked session.
func (a *nativeApp) undockedView(t *tab) {
	c := ui.Current()
	a.applyChrome(c)
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		t.frame.titleBar(func() {
			statusDot(t)
			ui.Text(t.title).Style(paneTitle, s.Grow(1), s.MinWidth(0))
			ui.Button("Session settings").OnClick(func() { a.openSettingsFor(t) })
			ui.Button("Dock").Label(func() string { return "Dock " + t.title.Get() }).OnClick(func() { a.dock(t) })
		})
		ui.Column().Style(paneStyle, s.Margin(0, 8, 8, 8)).Label(t.title).Children(func() {
			// Made again with the main window's panes, as a remade terminal replaces t.term.
			ui.DynamicOn(a.version.Get, func(int) { a.sessionBody(t, true) })
		})
	})
}

func (a *nativeApp) layout(key layoutKey) {
	first := a.tab(key.active)
	if first == nil {
		a.homeView()
		return
	}
	second := a.tab(key.split)
	if second == nil {
		a.pane(first, true)
		return
	}
	panes := func(t *tab, focus bool) func() { return func() { a.pane(t, focus) } }
	var split *ui.SplitElement
	if key.orientation == "vertical" {
		split = ui.SplitVerticalPercent(a.ratio, panes(first, false), panes(second, true))
	} else {
		split = ui.SplitPercent(a.ratio, panes(first, false), panes(second, true))
	}
	split.Gap(8).Reset(50).Style(fillStyle)
}

// pane shows a session: its bar, its terminal, and the command line of a
// session that is not interactive.
func (a *nativeApp) pane(t *tab, focus bool) {
	// The tab names the session, so the pane has no header; the pane being
	// typed in shows the accent.
	ui.Column().Style(paneStyle, s.FocusWithin(paneFocused)).Label(t.title).OnPressInside(func() { a.focused = t.id }).Children(func() {
		a.paneBody(t, focus)
	})
}

// endedBar offers to reconnect or close a session once it has ended.
func (a *nativeApp) endedBar(t *tab) {
	ui.Show(t.closed, func() {
		busy := ui.NewSignal(false)
		ui.Row().Style(endedBarStyle).Children(func() {
			ui.Text(func() string {
				if seconds := t.autoCloseSeconds.Get(); seconds > 0 {
					return fmt.Sprintf("Session ended. Closing in %ds", seconds)
				}
				return "Session ended"
			}).Style(mutedText, s.Grow(1), s.MinWidth(0))
			ui.Show(func() bool { return t.autoCloseSeconds.Get() > 0 }, func() {
				ui.Button("Keep Open").OnClick(func() { a.cancelAutoClose(t) })
			})
			ui.Button("Reconnect").Disabled(busy).OnClick(func() {
				busy.Set(true)
				a.reconnect(t, func() { busy.Set(false) })
			})
			ui.Button("Close now").OnClick(func() { a.closeTab(t) })
		})
	})
}

// paneBody shows a docked session's terminal and command line, or where
// an undocked one went.
func (a *nativeApp) paneBody(t *tab, focus bool) {
	ui.Show(t.undocked, func() {
		ui.Column().Style(emptyStyle).Children(func() {
			ui.Text("This session is in its own window.").Style(mutedText)
			ui.Button("Dock").Label(func() string { return "Dock " + t.title.Get() }).OnClick(func() { a.dock(t) })
		})
	}, func() { a.sessionBody(t, focus) })
}

func (a *nativeApp) sessionBody(t *tab, focus bool) {
	terminalFindDialog(t)
	ui.Show(func() bool { return t.connecting.Get() || t.retrying.Get() }, func() {
		a.connectionScreen(t)
	}, func() {
		if t.term != nil {
			view := terminal.View(t.term).Style(terminalArea).Label("Session output")
			view.DrawOver(func(p *ui.Painter, r ui.Rect) { drawCRT(p, r, t.prefs.Palette) })
			// No view.OnFocus: it would replace the terminal's own focus handler
			// and leave the cursor drawn hollow. The pane's press sets a.focused.
			if focus && t.info.Interactive {
				view.Focus()
			}
		} else {
			ui.Column().Style(emptyStyle).Children(func() {
				ui.Text("The terminal is unavailable.").Style(mutedText)
			})
		}
		if !t.info.Interactive {
			ui.Row().Style(commandRow).Children(func() {
				input := ui.TextInput(t.command).Placeholder("Command").OnSubmit(func() { a.sendCommand(t) }).
					Label(func() string { return "Command for " + t.title.Get() }).Disabled(t.closed).Style(s.Grow(1))
				input.OnFocus(func(on bool) {
					if on {
						a.focused = t.id
					}
				})
				if focus {
					input.Focus()
				}
				ui.Button("Send").Disabled(func() bool { return t.closed.Get() || t.sending.Get() }).
					OnClick(func() { a.sendCommand(t) })
			})
		}
		a.endedBar(t)
	})
}

// appVersion is set by the release build to the published tag.
var appVersion = "dev"

func (a *nativeApp) aboutDialog() {
	ui.Dialog(a.aboutOpen, func(panel ui.Element) {
		panel.Label("About KyroTerm").Style(dialogMedium)
		ui.Text("About KyroTerm").Style(titleStyle)
		ui.Text("Version " + appVersion)
		ui.Text(buildInfo()).Style(mutedText)
		ui.Text("License").Style(titleStyle)
		ui.ScrollView().Style(s.MaxHeight(200)).Children(func() { ui.Text(licenseText).Style(mutedText) })
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Check for updates").OnClick(func() {
				a.aboutOpen.Set(false)
				go checkUpdate(context.Background(), a.win, a.w.store, true)
			})
			ui.PrimaryButton("OK").OnClick(func() { a.aboutOpen.Set(false) })
		})
	})
}

func (a *nativeApp) sessionsDialog() {
	ui.Dialog(a.sessionsOpen, func(panel ui.Element) {
		panel.Label("Sessions").Style(dialogMedium)
		ui.Text("Sessions").Style(titleStyle)
		ui.Show(func() bool { return len(a.tabs.Get()) == 0 }, func() { ui.Text("No sessions").Style(mutedText) })
		ui.For(a.tabs, func(t *tab) string { return t.id }, func(t *tab) {
			ui.Row().Style(recordStyle).Children(func() {
				ui.Text(t.title).Style(s.Grow(1))
				ui.Text(t.sessionState).Style(mutedText)
				ui.Button("Open").Label(func() string { return "Open " + t.title.Get() }).OnClick(func() {
					a.sessionsOpen.Set(false)
					a.show(t.id)
				})
				ui.Button("Close").Label(func() string { return "Close " + t.title.Get() + " session" }).OnClick(func() { a.requestClose(t) })
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Done").OnClick(func() { a.sessionsOpen.Set(false) })
		})
	})
}

func (a *nativeApp) renameDialog() {
	ui.DialogFor(a.renaming, func(t *tab, panel ui.Element) {
		panel.Label("Rename tab").Style(s.Width(420), s.Gap(12))
		ui.Text("Rename tab").Style(titleStyle)
		name := ui.NewSignal(t.title.Peek())
		save := func() {
			title := strings.TrimSpace(name.Peek())
			if title == "" {
				title = t.info.Title
			}
			t.title.Set(title)
			if t.window != nil {
				t.window.SetTitle(title)
			}
			a.renaming.Set(nil)
		}
		ui.TextInput(name).Placeholder(t.info.Title).OnSubmit(save).
			SetTextSelection(0, len([]rune(name.Peek()))).Label("Tab name").Focus()
		ui.Text("Leave blank to restore the original name.").Style(mutedText)
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Cancel").OnClick(func() { a.renaming.Set(nil) })
			ui.PrimaryButton("Rename").OnClick(save)
		})
	})
}

// closeDialog asks before closing a running session.
func (a *nativeApp) closeDialog() {
	ui.DialogFor(a.closing, func(t *tab, panel ui.Element) {
		panel.Label("Close session").Style(s.Width(420), s.Gap(12))
		dontAsk := ui.NewSignal(false)
		problem := ui.NewSignal("")
		ui.Text(func() string { return "Close " + t.title.Get() + "?" }).Style(titleStyle)
		ui.Text("The session is still running. Closing it ends the connection or program.").Style(mutedText)
		ui.Checkbox(dontAsk, "Don't ask again")
		ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem).Style(errorText) })
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Cancel").OnClick(func() { a.closing.Set(nil) })
			ui.PrimaryButton("Close").Label("Confirm close").OnClick(func() {
				if dontAsk.Peek() {
					if err := a.rememberSkipClose(t); err != nil {
						problem.Set(err.Error())
						return
					}
				}
				a.closing.Set(nil)
				a.closeTab(t)
			})
		})
	})
}

// ask shows a confirmation over whatever shows.
func (a *nativeApp) ask(request *confirmRequest) {
	a.confirming.Set(request)
}

func (a *nativeApp) confirmDialog() {
	ui.DialogFor(a.confirming, func(r *confirmRequest, panel ui.Element) {
		panel.Label(r.title).Style(s.Width(460), s.Gap(12))
		answered := false
		ui.OnCleanup(func() {
			if !answered && r.onCancel != nil {
				r.onCancel()
			}
		})
		ui.Text(r.title).Style(titleStyle)
		if r.message != "" {
			ui.Text(r.message)
		}
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Cancel").OnClick(func() { a.confirming.Set(nil) })
			ok := r.ok
			if ok == "" {
				ok = "OK"
			}
			button := ui.PrimaryButton(ok)
			if r.destructive {
				button.Style(s.Background(s.Palette.Danger))
			}
			button.OnClick(func() {
				answered = true
				a.confirming.Set(nil)
				if r.onOK != nil {
					r.onOK()
				}
			})
		})
	})
}

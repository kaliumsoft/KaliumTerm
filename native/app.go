package native

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"kaliumterm/i18n"
	"kaliumterm/internal/sshtransport"
	"kaliumterm/internal/vt5250"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/plugins/terminal"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// tab is a session shown in the native window, with the terminal that
// shows its output. Its fields belong to the main thread.
type tab struct {
	keyReview        *ui.Signal[*hostKeyRequest]
	challenge        *ui.Signal[*challenge]
	stage            *ui.Signal[string]
	id               string
	info             sessionInfo
	title            *ui.Signal[string]
	s                *session
	term             *terminal.Terminal
	conn             *sessionConn
	prefs            terminalPrefs
	override         *ui.Signal[*storage.Settings]
	skipConfirm      bool
	closed           *ui.Signal[bool]
	command          *ui.Signal[string]
	sending          *ui.Signal[bool]
	findOpen         *ui.Signal[bool]
	receiving        *ui.Signal[bool] // checked to receive keystrokes typed elsewhere
	autoCloseSeconds *ui.Signal[int]
	autoCloseTimer   *time.Timer
	connecting       *ui.Signal[bool]
	retrying         *ui.Signal[bool]
	stopRetry        context.CancelFunc
	app              *nativeApp // the window showing the tab
	// The download folder picked in the session, the one the user declined to
	// save for its host, and when it was last used.
	downloadFolder, declinedFolder string
	folderUsed                     int
	// remaking is set while a new terminal waits to take over from term.
	remaking bool
	transfer *ui.Signal[*mainframeTransfer] // the IND$FILE transfer shown, or nil
	macro    *ui.Signal[vt5250.MacroState]  // of a 5250 session
}

type layoutKey struct {
	active  string
	tree    *paneNode // the group holding active, nil when it shows alone
	version int
}

// nativeApp is the state of the native window, which the view shows.
type nativeApp struct {
	downloads          *ui.Signal[[]*linkDownload]
	newDownloadSession func(context.Context, fileTarget) *fileSession
	w                  *workspace
	group              *windowGroup
	closeOK            bool // the user confirmed closing the window with sessions running
	win                *mygo.Window
	frame              *windowFrame
	ctx                atomic.Pointer[ui.Context] // of the window that opened this one, until its view is made
	loadErr            error

	tabs    *ui.Signal[[]*tab]
	active  *ui.Signal[string]
	focused *ui.Signal[string] // pane last typed in; see keyboardID
	// grab asks the pane of keyboardID to take the keyboard.
	grab *ui.Signal[int]
	// layouts are the groups of tabs shown together; a tab is in one at most.
	layouts *ui.Signal[[]*paneNode]
	strip   tabStrip
	version *ui.Signal[int]
	data    *ui.Signal[storage.Data]
	notice  *ui.Signal[string]
	prefs   terminalPrefs

	sessionsOpen *ui.Signal[bool]
	aboutOpen    *ui.Signal[bool]
	keysOpen     *ui.Signal[bool]
	// splitOpen shows the split dialog for splitReq; splitConnecting is set
	// while a new session for it is being opened.
	splitOpen       *ui.Signal[bool]
	splitReq        *splitRequest
	splitConnecting bool
	renaming        *ui.Signal[*tab]
	savingMacro     *ui.Signal[*tab] // the 5250 tab whose recording is being named
	hexMap          *ui.Signal[*tab] // the 5250 tab whose code page is shown
	closing         *ui.Signal[*tab]
	confirming      *ui.Signal[*confirmRequest]
	editing         *ui.Signal[*editorRequest]
	hostKey         *ui.Signal[*hostKeyRequest]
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
	// pickFolder shows the system's folder picker, and blocks; picking is
	// true while it is open.
	pickFolder func(parent *mygo.Window, from string) ([]string, error)
	// pickExport shows the system's save dialog, and blocks.
	pickExport func(parent *mygo.Window) (string, error)
	picking    bool
	// transferring is the open IND$FILE dialog; the pickers show the system's
	// file dialogs for it, and block.
	transferring                       *ui.Signal[*transferForm]
	pickTransferOpen, pickTransferSave func(parent *mygo.Window) (string, error)
}

// confirmRequest asks the user to confirm an action.
type confirmRequest struct {
	title, message, ok string
	destructive        bool
	lines              []textLine // a message with paths, instead of message
	extra              string     // a button that leaves the question open
	onExtra            func()
	onOK, onCancel     func()
	cancel             string // the Cancel button's label
	// check, when set, is a checkbox, with checkLines under it.
	check, checkLabel string
	checked           *ui.Signal[bool]
	checkLines        []textLine
}

func newNativeApp(w *workspace, loadErr error) *nativeApp {
	data := w.snapshot()
	a := &nativeApp{
		w: w, loadErr: loadErr, pickFolder: pickFolder, pickExport: pickExport,
		transferring: ui.NewSignal[*transferForm](nil), pickTransferOpen: pickTransferOpen, pickTransferSave: pickTransferSave,
		downloads: ui.NewSignalFunc([]*linkDownload(nil), nil), newDownloadSession: w.newFileSession,
		tabs:         ui.NewSignalFunc([]*tab(nil), nil),
		active:       ui.NewSignal(""),
		layouts:      ui.NewSignalFunc([]*paneNode(nil), nil),
		focused:      ui.NewSignal(""),
		grab:         ui.NewSignal(0),
		strip:        newTabStrip(),
		version:      ui.NewSignal(0),
		data:         ui.NewSignalFunc(data, nil),
		notice:       ui.NewSignal(""),
		prefs:        terminalPrefsOf(data.Settings),
		sessionsOpen: ui.NewSignal(false),
		aboutOpen:    ui.NewSignal(false),
		splitOpen:    ui.NewSignal(false),
		keysOpen:     ui.NewSignal(false),
		renaming:     ui.NewSignal[*tab](nil),
		savingMacro:  ui.NewSignal[*tab](nil),
		hexMap:       ui.NewSignal[*tab](nil),
		closing:      ui.NewSignal[*tab](nil),
		confirming:   ui.NewSignal[*confirmRequest](nil),
		editing:      ui.NewSignal[*editorRequest](nil),
		hostKey:      ui.NewSignal[*hostKeyRequest](nil),
		scanKeys:     w.scanForProblem,
	}
	a.group = &windowGroup{windows: []*nativeApp{a}, focused: a, receivers: ui.NewSignal(0), opened: ui.NewSignal(0), forwards: ui.NewSignal(0)}
	a.connect = newConnectForm()
	a.home = newHomeState(w.hostSystemsSaved())
	a.library = newLibraryState()
	a.settings = newSettingsState()
	a.sftp = newSFTPPicker()
	a.frame = newWindowFrame(func() *mygo.Window { return a.win })
	if loadErr != nil {
		a.notice.Set(i18n.T("The terminal library could not be loaded: %s", loadErr.Error()))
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
		a.openNative(nil)
		mygo.App.OnBeforeQuit(func(e *mygo.QuitEvent) {
			if a.group.focused.quitBlocked(e.SessionEnding) {
				e.PreventDefault()
			}
		})
		go checkUpdate(w.ctx, a.win, a.w.store, false)
		if loadErr != nil {
			go mygo.Dialog.Error(i18n.T("KaliumTerm could not load its terminal"), loadErr.Error()+"\n\n"+i18n.T("Put ghostty-vt.dll next to the executable, or connect to the internet once so that it can be downloaded."))
		}
	})
	err := mygo.App.Run()
	if saved := a.group.settingsSaved; saved != nil {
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

// update runs fn on the main thread with the window's signals. It runs fn even
// once the window has closed, which Context.Post does not: fn may be about a
// tab that moved to another.
func (a *nativeApp) update(fn func()) {
	if a.win != nil {
		a.win.Update(fn)
	} else if c := a.ctx.Load(); c != nil {
		c.Post(fn)
	}
}

func (a *nativeApp) menu() *mygo.Menu {
	run := func(fn func(a *nativeApp)) func(*mygo.MenuItem, *mygo.Window) {
		return func(*mygo.MenuItem, *mygo.Window) {
			a := a.group.focused
			a.update(func() { fn(a) })
		}
	}
	return mygo.NewMenu([]*mygo.MenuItem{
		{Role: mygo.RoleAppMenu},
		{Label: i18n.T("File"), Submenu: []*mygo.MenuItem{
			{Label: i18n.T("New local shell"), Accelerator: "CmdOrCtrl+Shift+T", Click: run(func(a *nativeApp) { a.newLocalShell() })},
			{Label: i18n.T("Connect…"), Accelerator: "CmdOrCtrl+Shift+N", Click: run((*nativeApp).openConnect)},
			{Label: i18n.T("Library"), Accelerator: "CmdOrCtrl+Shift+L", Click: run((*nativeApp).openLibrary)},
			{Label: i18n.T("Settings…"), Accelerator: "CmdOrCtrl+,", Click: run((*nativeApp).openSettings)},
			{Label: i18n.T("Sessions"), Click: run(func(a *nativeApp) { a.sessionsOpen.Set(true) })},
			mygo.Separator(),
			{Label: i18n.T("Close tab"), Accelerator: "CmdOrCtrl+Shift+W", Click: run(func(a *nativeApp) {
				if t := a.target(); t != nil {
					a.requestClose(t)
				}
			})},
			mygo.Separator(),
			{Role: mygo.RoleQuit},
		}},
		{Role: mygo.RoleEditMenu},
		{Label: i18n.T("Help"), Submenu: []*mygo.MenuItem{
			{Label: i18n.T("About KaliumTerm"), Click: run(func(a *nativeApp) { a.aboutOpen.Set(true) })},
		}},
		{Label: i18n.T("View"), Submenu: []*mygo.MenuItem{
			{Label: i18n.T("Split side by side"), Icon: sideBySideIcon, Click: run(func(a *nativeApp) { a.splitActive("horizontal") })},
			{Label: i18n.T("Split top and bottom"), Icon: topAndBottomIcon, Click: run(func(a *nativeApp) { a.splitActive("vertical") })},
			{Label: i18n.T("Show one pane"), Icon: onePaneIcon, Click: run(func(a *nativeApp) {
				if t := a.target(); t != nil {
					a.showAlone(t.id)
				}
			})},
			mygo.Separator(),
			{Label: i18n.T("Send keystrokes"), Click: run(func(a *nativeApp) { a.keysOpen.Set(true) })},
		}},
	})
}

// Tabs and sessions.

// keyboardID is the tab with the keyboard: the one of the pane last typed in
// while it shows, else the active one. It is tracked.
func (a *nativeApp) keyboardID() string {
	if id := a.focused.Get(); id != "" && a.visible(id) {
		return id
	}
	return a.active.Get()
}

// target is the session commands act on, that of keyboardID.
func (a *nativeApp) target() *tab { return a.tab(a.keyboardID()) }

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

func (a *nativeApp) startWithSettings(options sessionOptions, override *storage.Settings, done func(sessionInfo, error)) {
	a.markUsed(options.HostID)
	go func() {
		info, err := a.w.openSession(a.w.ctx, options, false, a.showNewForward)
		a.update(func() {
			if err == nil && a.live() != a { // closed meanwhile
				_ = a.w.closeSession(info.ID)
				return
			}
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
	if newWindow {
		a = a.openWindow(nil)
	}
	folder, declined, used := t.downloadFolder, t.declinedFolder, t.folderUsed
	a.startWithSettings(t.s.reconnect, t.override.Peek(), func(info sessionInfo, err error) {
		if err != nil {
			a.report(err)
			return
		}
		if twin := a.tab(info.ID); twin != nil {
			twin.downloadFolder, twin.declinedFolder, twin.folderUsed = folder, declined, used
		}
		a.show(info.ID)
	})
}

// registerWithSettings adds a tab for a session that the workspace created.
func (a *nativeApp) registerWithSettings(info sessionInfo, override *storage.Settings) *tab {
	if t := a.tab(info.ID); t != nil {
		return t
	}
	sess := a.w.lookup(info.ID)
	if sess == nil {
		return nil
	}
	t := &tab{app: a, id: info.ID, info: info, title: ui.NewSignal(info.Title), s: sess, skipConfirm: info.SkipCloseConfirm,
		closed: ui.NewSignal(false), command: ui.NewSignal(""), sending: ui.NewSignal(false), findOpen: ui.NewSignal(false), receiving: ui.NewSignal(false)}
	t.autoCloseSeconds = ui.NewSignal(0)
	t.challenge = ui.NewSignal[*challenge](nil)
	t.keyReview = ui.NewSignal[*hostKeyRequest](nil)
	t.stage = ui.NewSignal(i18n.K("Connecting"))
	t.connecting = ui.NewSignal(false)
	t.retrying = ui.NewSignal(false)
	t.override = ui.NewSignal(override)
	t.transfer = ui.NewSignal[*mainframeTransfer](nil)
	t.macro = ui.NewSignal(vt5250.MacroState{})
	a.watchMacro(t)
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
	if sess.ready != nil {
		a.forwardsChanged()
		go func() {
			select {
			case <-sess.ready:
				a.update(a.forwardsChanged)
			case <-sess.done:
			}
		}()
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
	if sess.states != nil {
		go func() {
			for {
				select {
				case <-sess.done:
					return
				case q := <-sess.challenges:
					a.update(func() {
						if t.s == sess {
							t.challenge.Set(q)
						}
					})
				case state := <-sess.states:
					a.update(func() {
						if t.s == sess {
							t.stage.Set(state)
						}
					})
				}
			}
		}()
	}
	go func() {
		if waiting {
			select {
			case <-sess.firstOutput:
				a.update(func() {
					if t.s == sess {
						t.connecting.Set(false)
					}
				})
			case <-sess.done:
			}
		}
		<-sess.done
		a.update(func() {
			a := t.app
			// The session's log entry is saved now; show it.
			a.data.Set(a.w.snapshot())
			if sess.ready != nil {
				defer a.forwardsChanged() // after any retry has started
			}
			if a.tab(t.id) != t {
				return
			}
			t.connecting.Set(false)
			if t.challenge != nil {
				t.challenge.Set(nil)
			}
			t.closed.Set(true)
			if sess.interrupted {
				a.retryConnection(t)
				return
			}
			var key *hostKeyError
			if errors.As(sess.failure, &key) {
				request := &hostKeyRequest{problem: key.problem, options: key.options, retry: func() {
					if t.app.tab(t.id) == t && t.s == sess {
						t.app.reconnect(t, func() {})
					}
				}}
				t.keyReview.Set(request)
				if a.hostKey.Peek() == nil {
					a.hostKey.Set(request)
				}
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
		a.report(fmt.Errorf(i18n.T("terminal for %s: %w"), t.title.Peek(), err))
		return
	}
	t.conn, t.term = conn, term
}

// terminalOptions are the options of a terminal of the window. Its links
// follow the settings as they are when clicked, so that turning link
// opening on or off needs no new terminal.
func (t *tab) terminalOptions(prefs terminalPrefs, conn io.ReadWriteCloser) terminal.Options {
	options := prefs.options(conn)
	options.OnPaste = func(d transfer.Data) bool {
		image, ok, err := clipboardPNG(d)
		if !ok {
			return false
		}
		if t.app == nil {
			return true
		}
		if err != nil {
			t.app.update(func() { t.app.report(fmt.Errorf(i18n.T("paste image: %w"), err)) })
			return true
		}
		t.app.pasteImage(t, image)
		return true
	}
	options.ContextMenu = func(m *ui.Menu) {
		if t.s == nil || t.app == nil {
			return
		}
		if midrange, ok := t.s.input.(*vt5250.Terminal); ok {
			m.Separator()
			t.app.screenMenu(m, t, midrange)
		}
		resetItem(m, t)
	}
	options.LinkAt = extensionlessLineLink
	options.OpenLink = func(link string) bool {
		if !t.prefs.OpenLinks {
			return true
		}
		if !keepNonWebLink(link) {
			return false
		}
		if t.app != nil && remotePath(link) && bareRemoteName(link) {
			cwd := ""
			if t.term != nil {
				cwd = t.term.Dir()
			}
			t.app.offerDownload(t, link, cwd)
			return true
		}
		if t.app != nil {
			cwd := ""
			if t.term != nil {
				cwd = t.term.Dir() // the click is handled with the terminal unlocked
			}
			t.app.offerDownload(t, link, cwd)
		}
		return true
	}
	return options
}

// listedName is the name on a row that holds nothing but one without a
// slash or a dot, or "".
func listedName(text string) string {
	fields := strings.Fields(text)
	if len(fields) != 1 {
		return ""
	}
	if name := strings.TrimSuffix(fields[0], "/"); bareRemoteName(name) {
		return name
	}
	return ""
}

// extensionlessLineLink lets a click on a one-name-per-line listing reach
// OpenLink for names the terminal's built-in path detector skips. It is asked
// before that detector and cannot see hyperlinks, so a lone word, which may
// be one, is left alone: only a name with another above or below it counts.
func extensionlessLineLink(screen terminal.LinkScreen, col, row int) (terminal.Link, bool) {
	text, cols := screen.RowText(row)
	name := listedName(text)
	above, _ := screen.RowText(row - 1)
	below, _ := screen.RowText(row + 1)
	if name == "" || listedName(above) == "" && listedName(below) == "" ||
		screen.Wraps(row) || screen.Wraps(row-1) {
		return terminal.Link{}, false
	}
	start := len([]rune(text[:strings.Index(text, name)]))
	end := start + len([]rune(name))
	if start >= len(cols) || end == 0 {
		return terminal.Link{}, false
	}
	col0, col1 := cols[start], cols[end-1]+1
	if col < col0 || col >= col1 {
		return terminal.Link{}, false
	}
	return terminal.Link{Text: name, Path: true,
		Spans: []terminal.LinkSpan{{Row: row, Col0: col0, Col1: col1}}}, true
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
		a.report(fmt.Errorf(i18n.T("terminal for %s: %w"), t.title.Peek(), err))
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
		a.update(func() {
			a := t.app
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

// show shows the tab id, in its group if it has one, and gives it the keyboard.
func (a *nativeApp) show(id string) {
	a.focused.Set(id)
	a.active.Set(id)
	a.grab.Update(func(v int) int { return v + 1 })
}

// pick is show from a dialog or a menu, which gives the keyboard back to where
// it was as it closes: show runs after that.
func (a *nativeApp) pick(id string) {
	a.update(func() {
		if a.tab(id) != nil {
			a.show(id)
			a.revealTab(id) // the active one may be hidden
		}
	})
}

// requestClose closes t, asking first while its session runs.
func (a *nativeApp) requestClose(t *tab) {
	if t.closed.Peek() || t.skipConfirm {
		a.closeAndOffer(t)
		return
	}
	a.closing.Set(t)
}

// quitBlocked asks before quitting with running sessions, as closing one tab
// does, or with download folders to save, and reports whether the quit must
// wait for the answer. It asks nothing as the system's session ends.
func (a *nativeApp) quitBlocked(sessionEnding bool) bool {
	// A destroyed window cannot ask, so it must not keep the program running.
	if sessionEnding {
		a.group.quitOK = true // the windows closing next ask nothing either
	}
	if a.group.quitOK || a.win != nil && a.win.IsDestroyed() {
		return false
	}
	offers := a.folderOffers(a.group.tabs(), a.group.unsaved...)
	ask := &confirmRequest{title: i18n.T("Quit KaliumTerm?"), ok: i18n.T("Quit"), destructive: true}
	message := i18n.T("Sessions are still running. Quitting ends them.")
	if slices.ContainsFunc(a.group.windows, func(b *nativeApp) bool { return b.downloading() }) || slices.ContainsFunc(a.group.files, func(v *filesWindow) bool { return v.busy.Peek() }) {
		message = i18n.T("Files are still being transferred. Quitting stops the transfers and ends all sessions.")
	} else if !slices.ContainsFunc(a.group.tabs(), (*tab).needsConfirm) {
		if len(offers) == 0 {
			return false
		}
		message, ask.destructive = "", false
	}
	save := a.folderCheck(ask, offers)
	ask.message = message
	ask.onOK = func() {
		if !save() {
			return
		}
		a.group.quitOK = true
		mygo.App.Quit()
	}
	a.ask(ask)
	return true
}

func (a *nativeApp) closeTab(t *tab) {
	a.cancelAutoClose(t)
	if t.retrying.Peek() {
		a.w.forgetForward(t.s.reconnect.RuleID) // stopped, not failed
	}
	t.stopReconnecting()
	_ = a.w.closeSession(t.info.ID)
	t.detachTerminal()
	a.removeTab(t)
	a.group.shareKeys()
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
		a.closeAndOffer(t)
		return
	}
	seconds := int((remaining + time.Second - 1) / time.Second)
	t.autoCloseSeconds.Set(seconds)
	t.autoCloseTimer = time.AfterFunc(remaining-time.Duration(seconds-1)*time.Second, func() {
		a.update(func() {
			if t.autoCloseTimer != nil {
				t.app.updateAutoClose(t, deadline)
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
		info, err := a.w.reconnectSession(a.w.ctx, id, a.showNewForward)
		a.update(func() {
			a := t.app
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
			if !a.visible(t.id) {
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
	t.keyReview.Set(nil)
	a.group.shareKeys()
	a.watchMacro(t)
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
		t.app.forwardsChanged()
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
			info, err := a.w.reconnectSession(ctx, id, a.showNewForward)
			if err != nil {
				var failure *sshtransport.Error
				if errors.Is(err, errSignOn) || errors.As(err, &failure) && !sshtransport.Retryable(err) {
					a.update(func() {
						if ctx.Err() == nil {
							t.stopReconnecting()
							t.app.report(err)
						}
					})
					return
				}
				continue
			}
			a.update(func() {
				if ctx.Err() != nil {
					_ = a.w.closeSession(info.ID)
					return
				}
				a := t.app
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
	if err := a.w.requireStore(); err != nil {
		return err
	}
	if err := a.w.store.Update(func(data *storage.Data) error {
		if hostID == "" {
			data.Settings.SkipCloseConfirm = true
			return nil
		}
		for i := range data.Hosts {
			if data.Hosts[i].ID == hostID {
				data.Hosts[i].SkipCloseConfirm = true
				return nil
			}
		}
		return errors.New(i18n.T("saved host not found"))
	}); err != nil {
		return err
	}
	a.data.Set(a.w.snapshot())
	for _, other := range a.group.tabs() {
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
		a.update(func() {
			t.sending.Set(false)
			if err != nil {
				t.app.report(err)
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
	c := ui.Current()
	a.ctx.Store(c)
	a.applyChrome(c)
	ui.Watch(func() terminalPrefs { return terminalPrefsOf(a.data.Get().Settings) }, func(prefs, _ terminalPrefs) {
		a.applyPrefs(prefs)
	})
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).OnDrop(func(d *draggedTab, _ ui.Point) { d.to = a }).Children(func() {
		a.header()
		ui.Show(func() bool { return a.notice.Get() != "" }, func() {
			ui.Row().Style(noticeStyle).Label(i18n.T("Notice")).Children(func() {
				ui.Text(a.notice).Style(s.Grow(1))
				ui.Button(i18n.T("Dismiss")).Style(s.TextColor(s.Palette.Text)).OnClick(func() { a.notice.Set("") })
			})
		})
		a.keysStrip()
		ui.Box().Style(workspaceStyle).Children(func() {
			ui.DynamicOn(func() layoutKey {
				// Which pane of a group is active or typed in makes nothing anew.
				key := layoutKey{tree: a.shownTree(), version: a.version.Get()}
				if key.tree == nil {
					key.active = a.active.Get()
				}
				return key
			}, a.layout)
		})
		a.downloadBar()
	})
	a.sessionsDialog()
	a.keysDialog()
	a.aboutDialog()
	a.connectDialog()
	a.splitDialog()
	a.sftpDialog()
	a.libraryDialog()
	a.editorDialog()
	a.renameDialog()
	a.macroDialog()
	a.hexMapDialog()
	a.closeDialog()
	a.transferDialog()
	a.confirmDialog()
	a.hostKeyDialog(a.hostKey)
}

func (a *nativeApp) header() {
	a.frame.titleBar(func() {
		ui.ButtonBase().Label(i18n.T("Menu")).Tooltip(i18n.T("Menu")).Style(iconButton).Menu(func(m *ui.Menu) {
			m.Item(i18n.T("New local shell")).OnClick(func() { a.newLocalShell() })
			m.Item(i18n.T("Connect…")).OnClick(a.openConnect)
			m.Item(i18n.T("Library")).OnClick(a.openLibrary)
			m.Item(i18n.T("Sessions")).OnClick(func() { a.sessionsOpen.Set(true) })
			m.Item(i18n.T("Send keystrokes")).OnClick(func() { a.keysOpen.Set(true) })
			m.Item(i18n.T("Settings…")).OnClick(a.openSettings)
			m.Item(i18n.T("About KaliumTerm")).OnClick(func() { a.aboutOpen.Set(true) })
		}).Children(func() { ui.Text("≡").Style(iconGlyph) })
		ui.Button(i18n.T("Library")).Style(chipStyle).OnClick(a.openLibrary)
		ui.Button("SFTP").Style(chipStyle).OnClick(a.openSFTP)
		ui.Row().Style(headerDivider)
		a.tabBar()
		ui.Show(func() bool { return a.tab(a.active.Get()) != nil }, func() {
			a.layoutButton()
			ui.ButtonBase().Label(i18n.T("Send keystrokes")).Tooltip(i18n.T("Send keystrokes")).Style(iconButton).OnClick(func() { a.keysOpen.Set(true) }).
				Children(func() { ui.Text("⌨").Style(s.FontSize(18), s.LineHeight(1)) })
		})
	}, func() { a.newLocalShell() })
}

// tabButton is a session's tab, with its close button at its leading edge,
// shown on the active tab and while the pointer is over the tab.
func (a *nativeApp) tabButton(t *tab) {
	current := func() bool { return a.visible(t.id) }
	keyboard := func() bool { return a.keyboardID() == t.id }
	// Styled after Selected, which would otherwise fill the active tab with the accent.
	over := ui.NewSignal(false)
	// The tabs of a group show as one: see tabInGroup.
	grouped := func() bool { in, _, _ := a.groupPlace(t.id); return in }
	first := func() bool { in, first, _ := a.groupPlace(t.id); return in && !first }
	last := func() bool { in, _, last := a.groupPlace(t.id); return in && !last }
	var el ui.Element
	el = ui.Row().Group().Role(ui.RoleTab).Label(t.title).Selected(keyboard).
		KeepFocus() // a drag leaves the keyboard where it is; a click shows the tab
	dragTab(el.
		Style(tabStyle, s.When(grouped, tabInGroup), s.When(first, tabAfterAnother), s.When(last, tabBeforeAnother),
			s.When(func() bool { return first() && last() }, tabBetween),
			s.Checked(tabActive), s.When(func() bool { return current() && !keyboard() }, tabGrouped), s.When(over, s.Background(s.Palette.SurfacePressed))).
		OnDragOver(func(_ *draggedTab, in bool) { over.Set(in) }).OnDrop(func(d *draggedTab, p ui.Point) { d.to, d.at, d.after = a, t, a.pastMiddle(el, t, p) }).OnClick(func() { a.show(t.id) }).OnPointer(func(ev ui.PointerEvent) {
		if ev.Kind == ui.PointerRelease && ev.Button == 0 && ev.Clicks == 2 {
			a.renaming.Set(t)
		}
	}).Draw(func(p *ui.Painter, r ui.Rect) { a.joinTabs(p, r, t) }).ContextMenu(a.tabMenu(t)).Children(func() {
		statusDot(t)
		ui.Text(t.title).Style(tabTitle)
		ui.Show(t.receiving, func() {
			ui.Box().Role(ui.RoleImage).Label(i18n.T("Receives keystrokes")).Tooltip(i18n.T("Receives keystrokes")).Style(s.NoShrink(true)).
				Children(func() { ui.Text("⌨").Style(s.FontSize(14), s.LineHeight(1), s.TextColor(s.Palette.Accent)) })
		})
		ui.ButtonBase().Label(func() string { return i18n.T("Close %s", t.title.Get()) }).Tooltip(i18n.T("Close")).Style(tabClose, s.When(current, tabCloseShown)).
			OnClick(func() { a.requestClose(t) }).Children(func() {
			ui.Text("×").Style(s.FontSize(14), s.LineHeight(1))
		})
	}), t)
}

// joinTabs fills the gap from a tab of a group to the next, so that the
// group reads as one.
func (a *nativeApp) joinTabs(p *ui.Painter, r ui.Rect, t *tab) {
	if in, _, last := a.groupPlace(t.id); in && !last {
		line := groupLine
		if a.visible(t.id) {
			line = shownGroupLine
		}
		p.Fill(ui.Rect{X: r.X + r.W, Y: r.Y, W: tabGap, H: r.H}, groupFill, 0)
		p.Fill(ui.Rect{X: r.X + r.W, Y: r.Y, W: tabGap, H: 2}, line, 0)
	}
}

// statusDot is a session's state: green while it runs, grey once it has
// ended. Assistive technology reads the session state.
func statusDot(t *tab) {
	ui.Box().Role(ui.RoleImage).Label(func() string { return i18n.T(t.sessionState()) }).Tooltip(func() string {
		state := i18n.T(t.sessionState())
		if t.s != nil && t.s.prepared.nativeSSH != nil {
			return i18n.T(previewEngine) + " · " + state
		}
		if t.s != nil && t.s.sshProbe != nil {
			return i18n.T(systemEngine) + " · " + state
		}
		return state
	}).
		Style(statusDotStyle, s.When(func() bool { return t.sessionState() != "Running" }, s.Background(s.Palette.TextMuted)))
}

func (t *tab) sessionState() string {
	switch {
	case t.retrying.Get():
		return i18n.K("Reconnecting")
	case t.connecting.Get():
		if t.stage != nil {
			return t.stage.Get()
		}
		return i18n.K("Connecting")
	case t.closed.Get():
		return i18n.K("Exited")
	}
	return i18n.K("Running")
}

// tabMenu is a session tab's secondary-click menu.
func (a *nativeApp) tabMenu(t *tab) func(m *ui.Menu) {
	return func(m *ui.Menu) {
		if t.term != nil {
			t.term.EditMenu(m)
			m.Separator()
			m.Item(i18n.T("Find in terminal")).OnClick(func() { a.findInTerminal(t) })
			resetItem(m, t)
			m.Separator()
		}
		m.Item(i18n.T("Rename tab…")).OnClick(func() { a.renaming.Set(t) })
		m.Item(i18n.T("Session settings…")).OnClick(func() { a.openSettingsFor(t) })
		receive := m.Item(i18n.T("Receive keystrokes")).Checked(t.receiving.Peek()).Disabled(!t.info.Interactive).OnClick(func() { a.toggleReceiving(t) })
		if !t.info.Interactive {
			receive.Tooltip(i18n.T(nonInteractiveReason))
		}
		m.Item(i18n.T("Duplicate session")).OnClick(func() { a.duplicateSession(t, false) })
		m.Item(i18n.T("Duplicate in new window")).OnClick(func() { a.duplicateSession(t, true) })
		if target, ok := a.sessionFiles(t); ok {
			_, connected := t.s.loggedIn()
			m.Item(i18n.T("Start SFTP")).Disabled(!connected).OnClick(func() {
				if t.s.prepared.nativeSSH != nil {
					target.SessionID = t.info.ID
				}
				a.openFiles(target, t.title.Get())
			})
		}
		if target, ok := a.midrangeFiles(t, false); ok {
			m.Item(i18n.T("Start SFTP")).Disabled(t.closed.Peek()).OnClick(func() { a.openFiles(target, t.title.Get()) })
		}
		if target, ok := a.midrangeFiles(t, true); ok {
			m.Item(i18n.T("Start FTP")).Disabled(t.closed.Peek()).OnClick(func() { a.openFiles(target, t.title.Get()) })
			m.Item(i18n.T("IBM i data…")).Disabled(t.closed.Peek()).OnClick(func() { a.openIBMiData(target, t.title.Get()) })
		}
		m.Separator()
		m.Item(i18n.T("Move to new window")).Disabled(len(a.tabs.Peek()) < 2).OnClick(func() { a.detachTab(t, nil) })
		if len(a.group.windows) > 1 {
			m.Submenu(i18n.T("Move to window"), func(m *ui.Menu) {
				for _, b := range a.group.windows {
					if b != a {
						m.Item(b.name()).OnClick(func() { a.moveTab(t, b, nil) })
					}
				}
			})
		}
		if t.stopRetry != nil {
			m.Item(i18n.T("Stop reconnecting")).OnClick(t.stopReconnecting)
		} else if t.closed.Peek() {
			m.Item(i18n.T("Reconnect")).OnClick(func() { a.reconnect(t, func() {}) })
		}
		if midrange, ok := t.s.input.(*vt5250.Terminal); ok {
			a.screenMenu(m, t, midrange)
			a.macroMenu(m, t, midrange)
		}
		if _, mainframe := t.s.input.(*mainframeTerminal); mainframe {
			reason := transferBlocked(t)
			item := m.Item(i18n.T("IND$FILE transfer…")).Disabled(reason != "").OnClick(func() { a.openTransfer(t) })
			if reason != "" {
				item.Tooltip(reason)
			}
			files := m.Item(i18n.T("Host files (TSO)…")).Disabled(t.closed.Peek()).OnClick(func() { a.openHostFiles(t) })
			if t.closed.Peek() {
				files.Tooltip(i18n.T("The session has ended; reconnect to see host files"))
			}
		}
		m.Separator()
		m.Submenu(i18n.T("Layout"), func(m *ui.Menu) { a.layoutItems(m, t) })
		m.Separator()
		m.Item(i18n.T("Close")).OnClick(func() { a.requestClose(t) })
	}
}

// layoutItems are the layout choices for t, of its pane's Layout button and
// its tab's menu.
func (a *nativeApp) layoutItems(m *ui.Menu, t *tab) {
	side, stacked := i18n.T("Split side by side"), i18n.T("Split top and bottom")
	if a.tree(t.id) != nil {
		side, stacked = i18n.T("Arrange side by side"), i18n.T("Arrange top and bottom")
	}
	split := func(orientation string) {
		// A group on screen is arranged as it is, without moving the keyboard.
		if a.tree(t.id) == nil || !a.visible(t.id) {
			a.show(t.id)
		}
		a.splitActive(orientation)
	}
	m.Item(side).Icon(sideBySideIcon).OnClick(func() { split("horizontal") })
	m.Item(stacked).Icon(topAndBottomIcon).OnClick(func() { split("vertical") })
	m.Item(i18n.T("Show one pane")).Icon(onePaneIcon).OnClick(func() { a.showAlone(t.id) })
}

func (a *nativeApp) layout(key layoutKey) {
	if key.tree != nil {
		a.splitView(key.tree)
	} else if t := a.tab(key.active); t != nil {
		a.pane(t)
	} else {
		a.homeView()
	}
}

// pane shows a session: its bar, its terminal, and the command line of a
// session that is not interactive.
func (a *nativeApp) pane(t *tab) {
	// The tab names the session, so the pane has no header; the pane being
	// typed in shows the accent.
	el := ui.Column().Style(paneStyle, s.FocusWithin(paneFocused)).Label(t.title).OnPressInside(func() { a.focused.Set(t.id) })
	a.dropPane(el, t)
	el.Children(func() {
		a.sessionBody(t)
	})
	// However the keyboard came into the pane.
	ui.Watch(el.FocusWithin, func(in, _ bool) {
		if in {
			a.focused.Set(t.id)
		}
	})
}

// endedBar offers to reconnect or close a session once it has ended.
func (a *nativeApp) endedBar(t *tab) {
	ui.Show(t.closed, func() {
		busy := ui.NewSignal(false)
		ui.Row().Style(endedBarStyle).Children(func() {
			ui.Text(func() string {
				if seconds := t.autoCloseSeconds.Get(); seconds > 0 {
					return i18n.T("Session ended. Closing in %ds", seconds)
				}
				return i18n.T("Session ended")
			}).Style(mutedText, s.Grow(1), s.MinWidth(0))
			ui.Show(func() bool { return t.autoCloseSeconds.Get() > 0 }, func() {
				ui.Button(i18n.T("Keep Open")).OnClick(func() { a.cancelAutoClose(t) })
			})
			ui.Show(func() bool { return t.keyReview.Get() != nil }, func() {
				ui.Button(i18n.T("Review host key")).OnClick(func() { a.hostKey.Set(t.keyReview.Peek()) })
			})
			if t.s.prepared.nativeSSH != nil && t.s.failure != nil && t.keyReview.Peek() == nil {
				ui.Button(i18n.T("Switch to System OpenSSH…")).OnClick(func() {
					a.cancelAutoClose(t)
					for _, r := range records(a.data.Peek(), "hosts") {
						if text(r["id"]) == a.hostOf(t) {
							r["ssh_engine"] = "openssh"
							a.editRecord("hosts", r)
							return
						}
					}
				})
			}
			ui.Button(i18n.T("Reconnect")).Disabled(busy).OnClick(func() {
				busy.Set(true)
				a.reconnect(t, func() { busy.Set(false) })
			})
			ui.Button(i18n.T("Close now")).OnClick(func() { a.closeAndOffer(t) })
		})
	})
}

// takeKeyboard gives el, in the pane of t, the keyboard while t is the tab
// with it: as el is made, and each time grab asks.
func (a *nativeApp) takeKeyboard(el ui.Element, t *tab) {
	ui.Watch(a.grab.Get, func(int, int) {
		if a.target() == t {
			el.Focus()
		}
	})
}

func (a *nativeApp) sessionBody(t *tab) {
	terminalFindDialog(t)
	if t.challenge != nil {
		challengeDialog(t.challenge)
	}
	ui.Show(func() bool { return t.connecting.Get() || t.retrying.Get() }, func() {
		a.connectionScreen(t)
	}, func() {
		if t.term != nil {
			view := terminal.View(t.term).Style(terminalArea).Label(i18n.T("Session output"))
			view.DrawOver(func(p *ui.Painter, r ui.Rect) { drawCRT(p, r, t.prefs.Palette) })
			// No view.OnFocus: it would replace the terminal's own focus handler
			// and leave the cursor drawn hollow. The pane follows its focus.
			_, printer := t.s.input.(printerInput)
			if t.info.Interactive || printer {
				a.takeKeyboard(view, t)
			}
			if _, mainframe := t.s.input.(*mainframeTerminal); mainframe {
				view.Style(s.Basis(0))
				a.transferBar(t)
				a.mainframeKeypad(t)
			}
			if midrange, ok := t.s.input.(*vt5250.Terminal); ok {
				view.Style(s.Basis(0))
				a.macroBar(t, midrange)
				a.midrangeKeypad(t, midrange)
			}
		} else {
			ui.Column().Style(emptyStyle).Children(func() {
				ui.Text(i18n.T("The terminal is unavailable.")).Style(mutedText)
			})
		}
		if _, printer := t.s.input.(printerInput); !t.info.Interactive && !printer {
			ui.Row().Style(commandRow).Children(func() {
				input := ui.TextInput(t.command).Placeholder(i18n.T("Command")).OnSubmit(func() { a.sendCommand(t) }).
					Label(func() string { return i18n.T("Command for %s", t.title.Get()) }).Disabled(t.closed).Style(s.Grow(1))
				a.takeKeyboard(input, t)
				ui.Button(i18n.T("Send")).Disabled(func() bool { return t.closed.Get() || t.sending.Get() }).
					OnClick(func() { a.sendCommand(t) })
			})
		}
		a.endedBar(t)
	})
}

func pfKeySequence(key int) string {
	if key < 1 || key > 24 {
		return ""
	}
	if key <= 4 {
		return fmt.Sprintf("\x1bO%c", 'P'+key-1)
	}
	if key <= 12 {
		codes := [...]int{15, 17, 18, 19, 20, 21, 23, 24}
		return fmt.Sprintf("\x1b[%d~", codes[key-5])
	}
	if key <= 16 {
		return fmt.Sprintf("\x1b[1;2%c", 'P'+key-13)
	}
	codes := [...]int{15, 17, 18, 19, 20, 21, 23, 24}
	return fmt.Sprintf("\x1b[%d;2~", codes[key-17])
}

var appVersion = "dev"

func (a *nativeApp) aboutDialog() {
	ui.Dialog(a.aboutOpen, func(panel ui.Element) {
		panel.Label(i18n.T("About KaliumTerm")).Style(dialogMedium)
		ui.Text(i18n.T("About KaliumTerm")).Style(titleStyle)
		ui.Text(i18n.T("Version %s", appVersion))
		ui.Text(buildInfo()).Style(mutedText)
		ui.Text(i18n.T("License")).Style(titleStyle)
		ui.ScrollView().Style(s.MaxHeight(200)).Children(func() { ui.Text(licenseText).Style(mutedText) })
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Copy")).OnClick(func() {
				ui.Current().WriteClipboard("KaliumTerm " + appVersion + "\n" + buildInfo())
			})
			ui.Button(i18n.T("Check for updates")).OnClick(func() {
				a.aboutOpen.Set(false)
				go checkUpdate(context.Background(), a.win, a.w.store, true)
			})
			ui.PrimaryButton(i18n.T("OK")).OnClick(func() { a.aboutOpen.Set(false) })
		})
	})
}

func (a *nativeApp) sessionsDialog() {
	ui.Dialog(a.sessionsOpen, func(panel ui.Element) {
		panel.Label(i18n.T("Sessions")).Style(dialogMedium)
		ui.Text(i18n.T("Sessions")).Style(titleStyle)
		ui.Show(func() bool { return len(a.tabs.Get()) == 0 }, func() { ui.Text(i18n.T("No sessions")).Style(mutedText) })
		ui.For(a.tabs, func(t *tab) string { return t.id }, func(t *tab) {
			ui.Row().Style(recordStyle).Children(func() {
				ui.Text(t.title).Style(s.Grow(1))
				ui.Text(func() string { return i18n.T(t.sessionState()) }).Style(mutedText)
				ui.Button(i18n.T("Open")).Label(func() string { return i18n.T("Open %s", t.title.Get()) }).OnClick(func() {
					a.sessionsOpen.Set(false)
					a.pick(t.id)
				})
				ui.Button(i18n.T("Close")).Label(func() string { return i18n.T("Close %s session", t.title.Get()) }).OnClick(func() { a.requestClose(t) })
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Done")).OnClick(func() { a.sessionsOpen.Set(false) })
		})
	})
}

func (a *nativeApp) renameDialog() {
	ui.DialogFor(a.renaming, func(t *tab, panel ui.Element) {
		panel.Label(i18n.T("Rename tab")).Style(s.Width(420), s.Gap(12))
		ui.Text(i18n.T("Rename tab")).Style(titleStyle)
		name := ui.NewSignal(t.title.Peek())
		save := func() {
			title := strings.TrimSpace(name.Peek())
			if title == "" {
				title = t.info.Title
			}
			t.title.Set(title)
			a.renaming.Set(nil)
		}
		ui.TextInput(name).Placeholder(t.info.Title).OnSubmit(save).
			SetTextSelection(0, len([]rune(name.Peek()))).Label(i18n.T("Tab name")).Focus()
		ui.Text(i18n.T("Leave blank to restore the original name.")).Style(mutedText)
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { a.renaming.Set(nil) })
			ui.PrimaryButton(i18n.T("Rename")).OnClick(save)
		})
	})
}

// closeDialog asks before closing a running session.
func (a *nativeApp) closeDialog() {
	ui.DialogFor(a.closing, func(t *tab, panel ui.Element) {
		panel.Label(i18n.T("Close session")).Style(s.Width(420), s.Gap(12))
		dontAsk := ui.NewSignal(false)
		problem := ui.NewSignal("")
		ui.Text(func() string { return i18n.T("Close %s?", t.title.Get()) }).Style(titleStyle)
		ui.Text(i18n.T("The session is still running. Closing it ends the connection or program.")).Style(mutedText)
		ui.Checkbox(dontAsk, i18n.T("Don't ask again"))
		folder := &confirmRequest{}
		saveFolder := a.folderCheck(folder, a.folderOffers([]*tab{t}))
		folder.checkbox()
		ui.Show(func() bool { return problem.Get() != "" }, func() { ui.Text(problem).Style(errorText) })
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { a.closing.Set(nil) })
			ui.PrimaryButton(i18n.T("Close")).Label(i18n.T("Confirm close")).OnClick(func() {
				if dontAsk.Peek() {
					if err := a.rememberSkipClose(t); err != nil {
						problem.Set(err.Error())
						return
					}
				}
				if !saveFolder() {
					problem.Set(a.notice.Peek())
					return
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
		c := ui.Current()
		ui.OnCleanup(func() {
			if !answered && r.onCancel != nil {
				r.onCancel()
			}
			c.Post(a.askUnsaved) // a question that waited for this one
		})
		ui.Text(r.title).Style(titleStyle)
		if r.message != "" {
			ui.Text(r.message)
		}
		if r.lines != nil {
			messageLines(r.lines)
		}
		r.checkbox()
		ui.Row().Style(buttonRow).Children(func() {
			if r.extra != "" {
				ui.Button(r.extra).OnClick(r.onExtra)
			}
			ui.Button(cmp.Or(r.cancel, i18n.T("Cancel"))).OnClick(func() { a.confirming.Set(nil) })
			ok := r.ok
			if ok == "" {
				ok = i18n.T("OK")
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

// checkbox shows the question's checkbox, if it has one.
func (r *confirmRequest) checkbox() {
	if r.check == "" {
		return
	}
	ui.Checkbox(r.checked, r.check).Label(r.checkLabel)
	messageLines(r.checkLines)
}

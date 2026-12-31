package native

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// filesWindow is the two-pane file manager, after Norton Commander: this
// computer on the left and an SSH host on the right, in a window of its own.
type filesWindow struct {
	a       *nativeApp
	target  fileTarget
	title   string
	window  *mygo.Window // nil in tests
	frame   *windowFrame
	c       *ui.Context
	ctx     context.Context
	cancel  context.CancelFunc
	session *fileSession
	alive   bool
	closeOK bool // the user confirmed closing with transfers running

	left, right *filePane
	active      *ui.Signal[*filePane]
	ratio       *ui.Signal[float32]

	// prompt is the question shown; those asked meanwhile wait in prompts.
	prompt  *ui.Signal[*filePrompt]
	prompts []*filePrompt
	answer  *ui.Signal[string]
	hostKey *ui.Signal[*hostKeyRequest]

	jobs     []*transferJob // waiting to run
	pending  []func()       // run once the host's side has listed
	held     []func()       // pending while a question's answer may retry
	busy     *ui.Signal[bool]
	queued   *ui.Signal[int]
	progress *ui.Signal[transferProgress]
	kind     *ui.Signal[transferKind]
	result   *ui.Signal[string]
	dest     string // where the running job copies or moves to
	stopJob  context.CancelFunc
	idle     chan struct{} // closed once the running job ended; nil without one
}

// filePrompt asks for a name or a decision. The first button is the default.
// canceled runs when it closes without an answer.
type filePrompt struct {
	title, message string
	asks           bool
	secret         bool // what it asks for is a password
	name           string
	lines          []textLine // a message with paths, instead of message
	buttons        []fileButton
	canceled       func()
}

type fileButton struct {
	label  string
	danger bool
	run    func(name string)
}

type filePane struct {
	v       *filesWindow
	label   string
	files   fileSystem
	start   string // the folder listed first; "" is the home folder
	dir     string // the folder entries are of; "" before the first listing
	path    *ui.Signal[string]
	entries []sftpEntry
	rows    *ui.Signal[[]sftpEntry] // entries sorted, after ".."
	order   *ui.Signal[ui.SortOrder]
	cursor  *ui.Signal[string]
	placed  string // where point last put the cursor, for moved to tell from a click
	marks   *ui.Set[string]
	status  *ui.Signal[string]
	table   *ui.TableElement[sftpEntry, string]
	// generation counts listings, so that only the latest one shows.
	generation int
}

// openFiles shows the SFTP window of target, opening it if there is none.
func (a *nativeApp) openFiles(target fileTarget, title string) *filesWindow {
	for _, v := range a.group.files {
		if v.target == target {
			if v.window != nil {
				v.window.Show()
				v.window.Focus()
			}
			return v
		}
	}
	v := a.newFilesWindow(target, title)
	a.group.files = append(a.group.files, v)
	if a.win == nil { // no native app, as in tests: the caller shows v.view
		return v
	}
	v.frame = newWindowFrame(func() *mygo.Window { return v.window })
	v.window = mygo.NewWindow(framed(mygo.WindowOptions{
		Title: target.kind() + " · " + title, Width: 1100, Height: 700, MinWidth: 640, MinHeight: 360,
		Content: ui.View(v.view),
	}))
	v.frame.track(v.window)
	v.window.OnClose(func(e *mygo.CloseEvent) {
		if v.closeBlocked() {
			e.PreventDefault()
		}
	})
	v.window.OnClosed(func() { a.update(v.closed) })
	return v
}

func (a *nativeApp) newFilesWindow(target fileTarget, title string) *filesWindow {
	ctx, cancel := context.WithCancel(a.w.ctx)
	v := &filesWindow{a: a, target: target, title: title, ctx: ctx, cancel: cancel, alive: true,
		session: a.w.newFileSession(a.w.ctx, target), ratio: ui.NewSignal[float32](50),
		prompt: ui.NewSignal[*filePrompt](nil), answer: ui.NewSignal(""), hostKey: ui.NewSignal[*hostKeyRequest](nil),
		busy: ui.NewSignal(false), queued: ui.NewSignal(0), progress: ui.NewSignal(transferProgress{}),
		kind: ui.NewSignal(transferCopy), result: ui.NewSignal("")}
	pane := func(label string, files fileSystem) *filePane {
		return &filePane{v: v, label: label, files: files, path: ui.NewSignal(""),
			rows: ui.NewSignalFunc([]sftpEntry(nil), nil), order: ui.NewSignal(ui.SortOrder{Column: "Name"}),
			cursor: ui.NewSignal(""), marks: ui.NewSet[string](), status: ui.NewSignal("")}
	}
	v.left, v.right = pane(i18n.T("This computer"), localFiles{}), pane(title, v.session)
	v.active = ui.NewSignal(v.left)
	v.session.challenge = v.askChallenge
	v.session.secrets, v.session.ask = a.typedPasswords(target), v.askSecret
	v.session.warn = v.warnPlain
	return v
}

// closed forgets the window and stops its transfers. The connection stays a
// moment for the running one to remove its incomplete file.
func (v *filesWindow) closed() {
	if !v.alive {
		return
	}
	v.alive = false
	v.a.group.files = slices.DeleteFunc(v.a.group.files, func(o *filesWindow) bool { return o == v })
	v.jobs = nil
	v.cancel()
	idle := v.idle
	go func() {
		if idle != nil {
			select {
			case <-idle:
			case <-time.After(5 * time.Second):
			}
		}
		v.session.Close()
	}()
}

func (v *filesWindow) close() {
	if v.window != nil {
		v.window.Close()
	} else if !v.closeBlocked() {
		v.closed()
	}
}

func (v *filesWindow) closeBlocked() bool {
	if v.closeOK || v.a.group.quitOK || !v.busy.Peek() {
		return false
	}
	v.ask(&filePrompt{title: i18n.T("Stop the transfers?"), message: i18n.T("Files are still being transferred. Closing this window stops them."),
		buttons: []fileButton{{label: i18n.T("Close window"), danger: true, run: func(string) { v.closeOK = true; v.close() }}}})
	return true
}

// post runs fn on the main thread while the window is open.
func (v *filesWindow) post(fn func()) {
	v.c.Post(func() {
		if v.alive {
			fn()
		}
	})
}

func (v *filesWindow) ask(p *filePrompt) {
	if v.prompt.Peek() != nil {
		v.prompts = append(v.prompts, p)
		return
	}
	v.answer.Set(p.name)
	v.prompt.Set(p)
}

// Panes.

func (p *filePane) other() *filePane {
	if p == p.v.left {
		return p.v.right
	}
	return p.v.left
}

// browse lists dir, with the cursor on the entry called on if it is there.
func (p *filePane) browse(dir, on string) {
	p.generation++
	generation := p.generation
	p.status.Set(i18n.T("Loading…"))
	go func() {
		current, entries, err := p.files.list(dir)
		p.v.post(func() {
			if generation != p.generation {
				return
			}
			if err != nil {
				p.status.Set(err.Error())
				if p == p.v.right {
					// Only the retry of a question below runs these: after
					// a failure, a later Refresh downloads nothing.
					p.v.held, p.v.pending = p.v.pending, nil
				}
				if errors.Is(err, errSeparate) {
					p.v.ask(&filePrompt{title: i18n.T("Open a separate connection?"), message: i18n.T("%s. Connect again using Built-in SSH?", err.Error()), buttons: []fileButton{{label: i18n.T("Connect separately"), run: func(string) {
						go func() {
							f := p.v.session
							f.mu.Lock()
							f.target.SessionID = ""
							f.mu.Unlock()
							p.v.post(func() { p.retry(dir, on) })
						}()
					}}}})
					return
				}
				var key *hostKeyError
				if errors.As(err, &key) {
					if key.options.presentedKey != "" {
						p.v.hostKey.Set(&hostKeyRequest{problem: key.problem, options: key.options, retry: func() { p.v.post(func() { p.retry(dir, on) }) }})
						return
					}
					p.v.a.raiseHostKey(func() *ui.Signal[*hostKeyRequest] { return p.v.hostKey }, &hostKeyRequest{problem: key.problem, options: key.options,
						retry: func() { p.v.post(func() { p.retry(dir, on) }) }},
						key.options.probe(), func() bool { return p.v.alive && generation == p.generation })
				}
				return
			}
			p.status.Set("")
			if current != p.dir {
				p.marks.Clear()
			}
			p.dir, p.entries = current, entries
			p.path.Set(current)
			names := map[string]bool{"..": true}
			for _, e := range entries {
				names[e.Name] = true
			}
			for _, name := range p.marks.PeekKeys() {
				if !names[name] {
					p.marks.Delete(name)
				}
			}
			p.sort()
			if !names[on] {
				on = ".."
			}
			p.point(on)
			if p == p.v.right {
				pending := p.v.pending
				p.v.pending = nil
				for _, fn := range pending {
					fn()
				}
			}
		})
	}()
}

// retry lists again after the question a failed listing asked was answered.
func (p *filePane) retry(dir, on string) {
	if p == p.v.right {
		p.v.pending, p.v.held = append(p.v.held, p.v.pending...), nil
	}
	p.browse(dir, on)
}

func (p *filePane) refresh() { p.browse(p.dir, p.cursor.Peek()) }

func (p *filePane) up() {
	if p.dir == "" {
		return
	}
	dir := p.files.parent(p.dir)
	name := strings.TrimLeft(strings.TrimPrefix(p.dir, dir), `/\`)
	p.browse(dir, name)
}

func (p *filePane) open(e sftpEntry) {
	switch {
	case e.Name == "..":
		p.up()
	case e.IsDir || e.isLink(): // a link to a file says so when listed
		p.browse(p.files.join(p.dir, e.Name), "")
	}
}

// sort shows the entries in the order chosen: folders first.
func (p *filePane) sort() {
	order := p.order.Peek()
	rows := slices.Clone(p.entries)
	slices.SortFunc(rows, func(a, b sftpEntry) int {
		if a.IsDir != b.IsDir {
			if a.IsDir {
				return -1
			}
			return 1
		}
		n := 0
		switch order.Column {
		case "Size":
			n = cmp.Compare(a.Size, b.Size)
		case "Modified":
			n = cmp.Compare(a.Modified, b.Modified)
		}
		if n == 0 {
			n = cmp.Or(strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), strings.Compare(a.Name, b.Name))
		}
		if order.Descending {
			n = -n
		}
		return n
	})
	p.rows.Set(append([]sftpEntry{{Name: "..", IsDir: true}}, rows...))
}

// chosen is what an action is for: the marked entries, else the one the
// cursor is on.
func (p *filePane) chosen() []sftpEntry {
	var out []sftpEntry
	for _, e := range p.entries {
		if p.marks.PeekHas(e.Name) || p.marks.PeekLen() == 0 && e.Name == p.cursor.Peek() {
			out = append(out, e)
		}
	}
	return out
}

func (p *filePane) toggle(name string) {
	if name != ".." && name != "" {
		p.marks.Toggle(name)
	}
}

func (p *filePane) index(name string) int {
	return slices.IndexFunc(p.rows.Peek(), func(e sftpEntry) bool { return e.Name == name })
}

func (p *filePane) point(name string) {
	if name != p.cursor.Peek() {
		p.placed = name
		p.cursor.Set(name)
	}
}

// moved marks entries as the cursor moves by a click with Ctrl or Shift.
func (p *filePane) moved(to, from string) {
	placed := p.placed
	p.placed = ""
	if to == placed {
		return
	}
	mods := p.v.c.Modifiers()
	switch {
	case mods&ui.Shift != 0:
		i, k := p.index(from), p.index(to)
		if i < 0 || k < 0 {
			return
		}
		for _, e := range p.rows.Peek()[min(i, k) : max(i, k)+1] {
			if e.Name != ".." {
				p.marks.Add(e.Name)
			}
		}
	case mods&ui.Cmd != 0:
		if p.marks.PeekLen() == 0 {
			p.toggle(from)
		}
		p.toggle(to)
	}
}

func (p *filePane) key(k ui.KeyEvent) bool {
	if k.Mods != 0 {
		return false
	}
	switch k.Key {
	case ui.KeyTab:
		p.other().table.Rows.Focus()
	case ui.KeyBackspace:
		p.up()
	case ui.KeyInsert:
		name := p.cursor.Peek()
		p.toggle(name)
		if rows, i := p.rows.Peek(), p.index(name); i >= 0 && i+1 < len(rows) {
			p.point(rows[i+1].Name)
			p.table.Rows.ScrollTo(i+1, s.End)
		}
	default:
		return false
	}
	return true
}

// place names the computer a pane is on, in a sentence.
func (p *filePane) place() string {
	if p == p.v.left {
		return i18n.T("this computer")
	}
	return plainText(p.v.title)
}

// shortName cuts the middle of a name longer than n characters.
func shortName(name string, n int) string {
	r := []rune(name)
	if len(r) <= n {
		return name
	}
	return string(r[:n/2]) + "…" + string(r[len(r)-(n-1-n/2):])
}

// Actions.

type fileAction struct {
	key   ui.Key
	label string
	run   func()
	to    bool // the label goes on to say where the other pane is
}

// toLabel is label with the computer of the pane across from p.
func toLabel(label string, p *filePane) string {
	return i18n.T("%s to %s", label, shortName(p.other().place(), 20))
}

func (v *filesWindow) button(action fileAction) {
	if !action.to {
		ui.Button(action.label).OnClick(action.run)
		return
	}
	ui.Button(func() string { return toLabel(action.label, v.active.Get()) }).OnClick(action.run).
		Tooltip(func() string {
			to := v.active.Get().other()
			to.rows.Get() // set by each listing, after dir
			tip := i18n.T("%s to %s", action.label, to.place())
			if to.dir != "" {
				tip = i18n.T("%s to %s on %s", action.label, plainText(to.dir), to.place())
			}
			return tip
		})
}

func (v *filesWindow) actions() []fileAction {
	return []fileAction{
		{key: ui.KeyF2, label: i18n.T("F2 Rename"), run: v.rename},
		{key: ui.KeyF3, label: i18n.T("F3 Info"), run: v.info},
		{key: ui.KeyF5, label: i18n.T("F5 Copy"), run: func() { v.transfer(transferCopy) }, to: true},
		{key: ui.KeyF6, label: i18n.T("F6 Move"), run: func() { v.transfer(transferMove) }, to: true},
		{key: ui.KeyF7, label: i18n.T("F7 New folder"), run: v.newFolder},
		{key: ui.KeyF8, label: i18n.T("F8 Delete"), run: v.delete},
		{key: ui.KeyF10, label: i18n.T("F10 Close"), run: v.close},
	}
}

// change runs an operation on p's folder and lists it again.
func (p *filePane) change(op func() error, on string) {
	go func() {
		err := op()
		p.v.post(func() {
			if err != nil {
				p.status.Set(err.Error())
				return
			}
			p.browse(p.dir, on)
		})
	}()
}

func (v *filesWindow) rename() {
	p := v.active.Peek()
	dir, name := p.dir, p.cursor.Peek()
	if dir == "" || name == ".." || p.index(name) < 0 {
		return
	}
	v.ask(&filePrompt{title: i18n.T("Rename"), message: i18n.T("New name"), asks: true, name: name, buttons: []fileButton{{label: i18n.T("Rename"), run: func(next string) {
		if next != name {
			p.change(func() error { return renameEntry(p.files, dir, name, next) }, next)
		}
	}}}})
}

func (v *filesWindow) newFolder() {
	p := v.active.Peek()
	dir := p.dir
	if dir == "" {
		return
	}
	v.ask(&filePrompt{title: i18n.T("New folder"), message: i18n.T("Folder name"), asks: true, buttons: []fileButton{{label: i18n.T("Create"), run: func(name string) {
		p.change(func() error {
			if err := validateFilename(name); err != nil {
				return err
			}
			return p.files.mkdir(p.files.join(dir, name))
		}, name)
	}}}})
}

// describe names one item, or counts several.
func describe(items []sftpEntry) string {
	if len(items) == 1 {
		return items[0].Name
	}
	return i18n.T("%d items", len(items))
}

func (v *filesWindow) delete() {
	p := v.active.Peek()
	items := p.chosen()
	if len(items) == 0 {
		return
	}
	job := &transferJob{kind: transferDelete, from: p.files, fromDir: p.dir, items: items}
	count, where := i18n.T("1 item"), p.files.join(p.dir, items[0].Name)
	if len(items) > 1 {
		count, where = describe(items), p.dir
	}
	v.ask(&filePrompt{title: i18n.T("Delete"), lines: []textLine{{text: i18n.T("Delete %s on %s?", count, p.place())}, {plainText(where), true},
		{text: i18n.T("Folders are deleted with everything in them. This cannot be undone.")}}, buttons: []fileButton{{label: i18n.T("Delete"), danger: true, run: func(string) { v.start(job) }}}})
}

func (v *filesWindow) transfer(kind transferKind) {
	p := v.active.Peek()
	v.offer(kind, p.files, p.dir, p.chosen(), p.other())
}

// offer asks before it copies or moves items from a folder to the one to shows.
func (v *filesWindow) offer(kind transferKind, from fileSystem, dir string, items []sftpEntry, to *filePane) {
	if len(items) == 0 || to.dir == "" {
		return
	}
	verb := i18n.T("Copy")
	if kind == transferMove {
		verb = i18n.T("Move")
	}
	job := &transferJob{kind: kind, from: from, to: to.files, fromDir: dir, toDir: to.dir, items: items, conflict: v.conflict}
	source := to.other() // the two sides are this computer and the host
	fromPath, toPath := from.join(dir, items[0].Name), to.files.join(to.dir, items[0].Name)
	if len(items) > 1 {
		fromPath, toPath = dir, to.dir
	}
	lines := []textLine{{text: i18n.T("From %s:", source.place())}, {plainText(fromPath), true}}
	if len(items) > 1 {
		lines = append(lines, textLine{text: describe(items)})
	}
	lines = append(lines, textLine{text: i18n.T("To %s:", to.place())}, textLine{plainText(toPath), true})
	if kind == transferMove {
		lines = append(lines, textLine{text: i18n.N("It will be deleted from %s after the copy finishes.",
			"They will be deleted from %s after the copy finishes.", len(items), source.place())})
	}
	v.ask(&filePrompt{title: i18n.T("%s to %s", verb, shortName(to.place(), 40)), lines: lines,
		buttons: []fileButton{{label: verb, run: func(string) { v.start(job) }}}})
}

// draggedFiles are entries dragged from a pane, as they were at the start.
type draggedFiles struct {
	from  *filePane
	dir   string
	items []sftpEntry
}

// drag is what dragging a row takes along: the marked entries if it is one
// of them, else its own.
func (p *filePane) drag(row int) any {
	rows := p.rows.Peek()
	if row >= len(rows) || rows[row].Name == ".." {
		return nil
	}
	items := []sftpEntry{rows[row]}
	if p.marks.PeekHas(rows[row].Name) {
		items = p.chosen()
	}
	return draggedFiles{p, p.dir, items}
}

// dropped offers to copy files dropped from another program to the host.
func (p *filePane) dropped(names []string) {
	folders := map[string][]sftpEntry{}
	for _, name := range names {
		e, err := localFiles{}.lstat(name)
		if err == nil {
			err = validateFilename(e.Name)
		}
		if err != nil {
			p.status.Set(err.Error())
			return
		}
		dir := filepath.Dir(name)
		folders[dir] = append(folders[dir], e)
	}
	for dir, items := range folders {
		p.v.offer(transferCopy, localFiles{}, dir, items, p)
	}
}

// menu is an entry's secondary-click menu.
func (p *filePane) menu(m *ui.Menu, e sftpEntry, _ int) {
	v := p.v
	v.active.Set(p)
	p.point(e.Name)
	// The menu is for the entry clicked, never for others marked before.
	if !p.marks.PeekHas(e.Name) {
		p.marks.Clear()
	}
	if e.IsDir || e.isLink() {
		m.Item(i18n.T("Open")).OnClick(func() { p.open(e) })
	}
	if e.Name != ".." {
		m.Item(toLabel(i18n.T("Copy"), p) + "…").OnClick(func() { v.transfer(transferCopy) })
		m.Item(toLabel(i18n.T("Move"), p) + "…").OnClick(func() { v.transfer(transferMove) })
		m.Separator()
		m.Item(i18n.T("Rename…")).OnClick(v.rename)
		m.Item(i18n.T("Delete…")).OnClick(v.delete)
		m.Item(i18n.T("File info")).OnClick(v.info)
	}
	m.Separator()
	p.folderMenu(m)
}

func (p *filePane) folderMenu(m *ui.Menu) {
	m.Item(i18n.T("New folder…")).OnClick(func() { p.v.active.Set(p); p.v.newFolder() })
	m.Item(i18n.T("Refresh")).OnClick(p.refresh)
}

// info shows what the listing says about the entry at the cursor.
func (v *filesWindow) info() {
	p := v.active.Peek()
	i := p.index(p.cursor.Peek())
	if i < 0 || p.cursor.Peek() == ".." {
		return
	}
	e := p.rows.Peek()[i]
	v.ask(&filePrompt{title: e.Name, message: fileInfo(e, p.files.join(p.dir, e.Name))})
}

func fileInfo(e sftpEntry, path string) string {
	kind := i18n.T("Special file")
	switch {
	case e.IsDir:
		kind = i18n.T("Folder")
	case e.isLink():
		kind = i18n.T("Symbolic link")
	case e.isFile():
		kind = i18n.T("File")
	}
	lines := []string{i18n.T("Path: %s", path), i18n.T("Type: %s", kind)}
	if e.isFile() {
		lines = append(lines, i18n.T("Size: %s (%d bytes)", fileSize(e.Size), e.Size))
	}
	if e.Modified != 0 {
		lines = append(lines, i18n.T("Modified: %s", time.Unix(int64(e.Modified), 0).Format("2006-01-02 15:04:05")))
	}
	if mode := e.Mode & 0o7777; mode != 0 {
		lines = append(lines, i18n.T("Permissions: %s (%04o)", os.FileMode(mode & 0o777).String()[1:], mode))
	}
	if e.Owner != "" {
		lines = append(lines, i18n.T("Owner: %s", e.Owner))
	}
	return strings.Join(lines, "\n")
}

// conflict asks what to do about a file that exists, from a job's goroutine.
func (v *filesWindow) conflict(ctx context.Context, name string) (conflictAnswer, error) {
	answers := make(chan *conflictAnswer, 1)
	button := func(label string, answer conflictAnswer) fileButton {
		return fileButton{label: label, danger: answer.overwrite, run: func(string) { answers <- &answer }}
	}
	v.post(func() {
		if ctx.Err() != nil {
			return
		}
		lines := []textLine{{text: i18n.T("This already exists on %s:", v.dest)}, {plainText(name), true}}
		// A library file system member cannot be uploaded beside and renamed.
		if v.target.FTP != "" && strings.HasPrefix(strings.ToUpper(name), "/QSYS.LIB/") {
			lines = append(lines, textLine{text: i18n.T("The member is written in place: if the upload fails, it is left incomplete.")})
		}
		v.ask(&filePrompt{title: i18n.T("File exists"), lines: lines, canceled: func() { answers <- nil },
			buttons: []fileButton{button(i18n.T("Skip"), conflictAnswer{}), button(i18n.T("Skip all"), conflictAnswer{all: true}),
				button(i18n.T("Overwrite"), conflictAnswer{overwrite: true}), button(i18n.T("Overwrite all"), conflictAnswer{overwrite: true, all: true})}})
	})
	select {
	case answer := <-answers:
		if answer == nil {
			return conflictAnswer{}, context.Canceled
		}
		return *answer, nil
	case <-ctx.Done():
		return conflictAnswer{}, ctx.Err()
	}
}

// askSecret asks for a password or code ssh wants, from the goroutine that
// connects.
func (v *filesWindow) askSecret(ctx context.Context, prompt string, again bool) (string, bool) {
	message := prompt
	if again {
		message = i18n.T("That was not accepted. %s", prompt)
	}
	return v.askChallenge(ctx, message, false)
}
func (v *filesWindow) askChallenge(ctx context.Context, message string, echo bool) (string, bool) {
	answers := make(chan *string, 1)
	p := &filePrompt{title: i18n.T("Log in to %s", v.title), message: message, asks: true, secret: !echo, canceled: func() { answers <- nil },
		buttons: []fileButton{{label: i18n.T("Log in"), run: func(secret string) { answers <- &secret }}}}
	v.post(func() {
		if ctx.Err() == nil {
			v.ask(p)
		}
	})
	select {
	case secret := <-answers:
		if secret == nil {
			return "", false
		}
		return *secret, true
	case <-ctx.Done():
		// The server gave up waiting.
		v.post(func() {
			v.prompts = slices.DeleteFunc(v.prompts, func(o *filePrompt) bool { return o == p })
			if v.prompt.Peek() == p {
				v.prompt.Set(nil)
			}
		})
		return "", false
	}
}

// warnPlain asks before a password is sent unencrypted.
func (v *filesWindow) warnPlain(ctx context.Context) bool {
	answers := make(chan bool, 1)
	v.post(func() {
		if ctx.Err() == nil {
			v.ask(&filePrompt{title: i18n.T("Connect without encryption?"),
				message:  i18n.T("Plain FTP sends your user name, password and files unencrypted: anyone on the network can read them."),
				canceled: func() { answers <- false },
				buttons:  []fileButton{{label: i18n.T("Send unencrypted"), danger: true, run: func(string) { answers <- true }}}})
		}
	})
	select {
	case ok := <-answers:
		return ok
	case <-ctx.Done():
		return false
	}
}

// start queues a job; one runs at a time.
func (v *filesWindow) start(job *transferJob) {
	for _, p := range []*filePane{v.left, v.right} {
		if p.files == job.from && p.dir == job.fromDir {
			p.marks.Clear()
		}
	}
	v.jobs = append(v.jobs, job)
	if v.busy.Peek() {
		v.queued.Set(len(v.jobs))
		return
	}
	v.next()
}

func (v *filesWindow) next() {
	if len(v.jobs) == 0 {
		v.busy.Set(false)
		return
	}
	job := v.jobs[0]
	v.jobs = v.jobs[1:]
	v.queued.Set(len(v.jobs))
	ctx, stop := context.WithCancel(v.ctx)
	v.stopJob = stop
	v.kind.Set(job.kind)
	v.dest = ""
	if job.to != nil {
		v.dest = v.right.place()
		if _, local := job.to.(localFiles); local {
			v.dest = v.left.place()
		}
	}
	dest := v.dest
	v.progress.Set(transferProgress{})
	v.result.Set("")
	v.busy.Set(true)
	job.progress = throttled(func(p transferProgress) { v.post(func() { v.progress.Set(p) }) })
	idle := make(chan struct{})
	v.idle = idle
	go func() {
		err := job.run(ctx)
		stop()
		close(idle)
		v.post(func() {
			v.result.Set(transferResult(job, dest, err))
			for _, p := range []*filePane{v.left, v.right} {
				if p.dir != "" {
					p.refresh()
				}
			}
			v.next()
		})
	}()
}

func transferResult(job *transferJob, dest string, err error) string {
	done := i18n.T(string(job.kind))
	if dest != "" {
		done += i18n.T(" to %s", dest)
	}
	switch {
	case errors.Is(err, context.Canceled):
		return i18n.T("%s was canceled. Finished files were kept.", done)
	case err != nil:
		return i18n.T("%s stopped: %s", done, err.Error())
	case job.state.Skipped > 0:
		return i18n.T("%s finished. Skipped %d existing files, links or special files.", done, job.state.Skipped)
	}
	return i18n.T("%s finished.", done)
}

// The view.

// translatedColumns is columns with their titles in the interface's language.
func translatedColumns(columns []ui.TableColumn) []ui.TableColumn {
	columns = slices.Clone(columns)
	for i := range columns {
		columns[i].Title = i18n.T(columns[i].Title)
	}
	return columns
}

var fileColumns = []ui.TableColumn{
	{Title: i18n.K("Name"), ID: "Name", Sortable: true, MinWidth: 120},
	{Title: i18n.K("Size"), ID: "Size", Sortable: true, Width: 90, Align: s.End},
	{Title: i18n.K("Modified"), ID: "Modified", Sortable: true, Width: 140},
}

var (
	filesPaneStyle = s.Of(s.Width(s.Fill), s.Height(s.Fill), s.MinWidth(0), s.MinHeight(0), s.Padding(8), s.Gap(6),
		s.BorderWidth(1), s.BorderColor(s.Palette.Border), s.Radius(8), s.Overflow(s.Clip))
	markedText = s.Of(s.TextColor(s.Palette.Accent), s.FontWeight(s.Bold))
)

func fileSize(n uint64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	size, unit := float64(n)/1024, 0
	for size >= 1024 && unit < 4 {
		size, unit = size/1024, unit+1
	}
	return fmt.Sprintf("%.1f %cB", size, "KMGTP"[unit])
}

func (v *filesWindow) view() {
	v.c = ui.Current()
	v.a.applyChrome(v.c)
	actions := v.actions()
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).OnKey(func(k ui.KeyEvent) bool {
		if v.prompt.Peek() != nil || v.hostKey.Peek() != nil {
			return false
		}
		if k.Mods == ui.Cmd && k.Key == ui.KeyR {
			v.active.Peek().refresh()
			return true
		}
		for _, action := range actions {
			if k.Mods == 0 && k.Key == action.key {
				if !k.Repeat {
					action.run()
				}
				return true
			}
		}
		return false
	}).Children(func() {
		if v.frame != nil {
			v.frame.titleBar(func() { ui.Text(v.target.kind() + " · " + v.title).Style(paneTitle) })
		}
		ui.Box().Style(workspaceStyle).Children(func() {
			ui.SplitPercent(v.ratio, v.left.view, v.right.view).Gap(8).Reset(50).Style(fillStyle)
		})
		v.transferBar()
		ui.Row().Style(toolbarStyle, s.Padding(0, 8, 8, 8)).Children(func() {
			for _, action := range actions {
				v.button(action)
			}
			ui.Button(i18n.T("Refresh")).OnClick(func() { v.active.Peek().refresh() })
		})
	})
	v.promptDialog()
	v.a.hostKeyDialog(v.hostKey)
	v.c.Post(func() {
		v.left.browse(v.left.start, "")
		v.right.browse("", "")
		v.left.table.Rows.Focus()
	})
}

func (p *filePane) view() {
	v := p.v
	over := ui.NewSignal(false)
	pane := ui.Column().Label(p.label).Style(filesPaneStyle, s.When(func() bool { return v.active.Get() == p }, s.BorderColor(s.Palette.Accent)),
		s.When(over, s.Background(s.Palette.Surface))).
		OnPressInside(func() { v.active.Set(p) }).ContextMenu(p.folderMenu).
		OnDragOver(func(d draggedFiles, in bool) { over.Set(in && d.from == p.other()) }).
		OnDrop(func(d draggedFiles, _ ui.Point) {
			if d.from == p.other() {
				v.offer(transferCopy, d.from.files, d.dir, d.items, p)
			}
		})
	if p == v.right { // copies are between this computer and the host
		pane.OnFileDragOver(over.Set).OnFileDrop(p.dropped)
	}
	pane.Children(func() {
		heading := p.label
		if p == v.right {
			heading = i18n.T("Server: %s", plainText(p.label))
		}
		ui.Text(heading).Style(paneTitle, s.Grow(0))
		ui.TextInput(p.path).OnSubmit(func() { p.browse(strings.TrimSpace(p.path.Peek()), "") }).Label(i18n.T("Folder on %s", p.label))
		table := ui.Table(p.rows, func(e sftpEntry) string { return e.Name }, translatedColumns(fileColumns), p.cell).
			Sort(p.order).Select(p.cursor).OnActivate(p.open).RowHeight(26).
			CellMenu(p.menu).DragRows(func(rows []int) any { return p.drag(rows[0]) }).
			DragLabel(func(rows []int) string {
				if d, ok := p.drag(rows[0]).(draggedFiles); ok {
					return describe(d.items)
				}
				return ""
			}).
			RowLabel(func(e sftpEntry) string { return e.Name }).Label(i18n.T("Files on %s", p.label)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		table.OnKey(p.key)
		table.Rows.SelectionColor(s.Palette.SurfacePressed) // the muted and accent texts are not readable on the accent
		p.table = table
		ui.Watch(p.order.Get, func(_, _ ui.SortOrder) { p.sort() })
		ui.Watch(p.cursor.Get, p.moved)
		ui.Watch(table.FocusWithin, func(on, _ bool) {
			if on {
				v.active.Set(p)
			}
		})
		ui.Text(p.summary).Role(ui.RoleStatus).Style(smallMuted)
	})
}

func (p *filePane) cell(e sftpEntry, col int) {
	marked := s.When(func() bool { return p.marks.Has(e.Name) }, markedText)
	switch col {
	case 0:
		name := e.Name
		if e.IsDir && name != ".." {
			name += "/"
		} else if e.isLink() {
			name += " →"
		}
		ui.Text(name).Style(s.SingleLine(true), marked)
	case 1:
		if e.IsDir {
			ui.Text(i18n.T("Folder")).Style(smallMuted)
		} else {
			ui.Text(fileSize(e.Size)).Style(marked)
		}
	case 2:
		if e.Modified != 0 {
			ui.Text(time.Unix(int64(e.Modified), 0).Format("2006-01-02 15:04")).Style(smallMuted)
		}
	}
}

// summary is the pane's status line: a problem, the marks or the count.
func (p *filePane) summary() string {
	if status := p.status.Get(); status != "" {
		return status
	}
	rows := p.rows.Get()
	count, size := 0, uint64(0)
	for _, e := range rows {
		if p.marks.Has(e.Name) {
			count++
			if !e.IsDir {
				size += e.Size
			}
		}
	}
	if count > 0 {
		return i18n.T("%d marked, %s", count, fileSize(size))
	}
	return i18n.T("%d items", max(len(rows)-1, 0))
}

func (v *filesWindow) transferBar() {
	ui.Show(func() bool { return v.busy.Get() || v.result.Get() != "" }, func() {
		ui.Row().Style(toolbarStyle, s.Padding(0, 8, 8, 8)).Children(func() {
			ui.Text(func() string {
				if !v.busy.Get() {
					return v.result.Get()
				}
				p := v.progress.Get()
				what := p.Name
				if v.dest != "" {
					what += i18n.T(" to %s", shortName(v.dest, 40))
				}
				text := i18n.T("%s %s · %d/%d files", i18n.T(string(v.kind.Get())), what, p.Files, p.Total)
				if p.PendingDirs > 0 {
					text = i18n.T("%s %s · %d files · %s", i18n.T(string(v.kind.Get())), what, p.Files, fileSize(p.Bytes))
				} else if p.Size > 0 {
					text += i18n.T(" · %s of %s", fileSize(p.Bytes), fileSize(p.Size))
				}
				if n := v.queued.Get(); n > 0 {
					text += i18n.T(" · %d queued", n)
				}
				return text
			}).Label(i18n.T("Transfer")).Role(ui.RoleStatus).Style(s.Grow(1), s.MinWidth(200))
			ui.Show(v.busy.Get, func() {
				ui.ProgressBar(func() float64 {
					p := v.progress.Get()
					switch {
					case p.PendingDirs > 0:
						return -1
					case p.Size > 0:
						return min(float64(p.Bytes)/float64(p.Size), 1)
					case p.Total > 0:
						return float64(p.Files) / float64(p.Total)
					}
					return -1
				}).Label(i18n.T("Transfer progress")).Style(s.Width(180))
				ui.Button(i18n.T("Cancel")).Label(i18n.T("Cancel transfer")).OnClick(func() { v.stopJob() })
			})
		})
	})
}

func (v *filesWindow) promptDialog() {
	ui.DialogFor(v.prompt, func(p *filePrompt, panel ui.Element) {
		panel.Label(p.title).Style(dialogMedium)
		answered := false
		ui.OnCleanup(func() {
			if !answered && p.canceled != nil {
				p.canceled()
			}
			if p.secret {
				v.answer.Set("")
			}
			v.c.Post(func() {
				if len(v.prompts) > 0 && v.prompt.Peek() == nil {
					next := v.prompts[0]
					v.prompts = v.prompts[1:]
					v.ask(next)
				}
			})
		})
		answer := func(b fileButton) {
			answered = true
			text := v.answer.Peek()
			if !p.secret {
				text = strings.TrimSpace(text)
			}
			v.prompt.Set(nil)
			b.run(text)
		}
		ui.Text(p.title).Style(titleStyle)
		if p.lines != nil {
			messageLines(p.lines)
		} else {
			ui.Text(p.message)
		}
		if p.asks {
			ui.TextInput(v.answer).Password(p.secret).OnSubmit(func() { answer(p.buttons[0]) }).Label(p.message).Focus()
		}
		ui.Row().Style(buttonRow, s.Wrap(true)).Children(func() {
			if len(p.buttons) == 0 {
				ui.PrimaryButton(i18n.T("Close")).OnClick(func() { v.prompt.Set(nil) }).Focus()
				return
			}
			ui.Button(i18n.T("Cancel")).OnClick(func() { v.prompt.Set(nil) })
			for i, b := range p.buttons {
				newButton := ui.Button[string]
				if i == 0 {
					newButton = ui.PrimaryButton[string]
				}
				button := newButton(b.label)
				if b.danger {
					button.Style(s.Background(s.Palette.Danger))
				}
				button.OnClick(func() { answer(b) })
				if i == 0 && !p.asks {
					button.Focus()
				}
			}
		})
	})
}

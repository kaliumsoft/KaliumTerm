package native

import (
	"cmp"
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	kalium3270 "github.com/kaliumsoft/Kalium3270"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// hostFiles is the files screen of a TSO session: this computer on the left,
// datasets and their members on the right. It drives the session its tab shows.
type hostFiles struct {
	// v lends the local pane, the prompts and the window handling of the SFTP
	// screen. It has no SFTP session: never call v.closed.
	v  *filesWindow
	t  *tab
	mf *mainframeTerminal

	prefix   *ui.Signal[string]
	listed   string // the prefix datasets are of
	datasets []string
	cache    map[string]tsoDataset
	open     *ui.Signal[string] // the dataset shown, or "" for the dataset list
	rows     *ui.Signal[[]string]
	cursor   *ui.Signal[string]
	text     *ui.Signal[bool]
}

// openHostFiles shows the host files window of t, opening it if there is none.
func (a *nativeApp) openHostFiles(t *tab) *hostFiles {
	mf, ok := t.s.input.(*mainframeTerminal)
	if !ok {
		return nil
	}
	if h := mf.files; h != nil {
		if h.v.window != nil {
			h.v.window.Show()
			h.v.window.Focus()
		}
		return h
	}
	v := &filesWindow{a: a, alive: true, title: t.title.Peek(), cancel: func() {},
		prompt: ui.NewSignal[*filePrompt](nil), answer: ui.NewSignal(""), busy: ui.NewSignal(false)}
	v.left = &filePane{v: v, label: i18n.T("This computer"), files: localFiles{}, path: ui.NewSignal(""),
		rows: ui.NewSignalFunc([]sftpEntry(nil), nil), order: ui.NewSignal(ui.SortOrder{Column: "Name"}),
		cursor: ui.NewSignal(""), marks: ui.NewSet[string](), status: ui.NewSignal("")}
	v.active = ui.NewSignal(v.left)
	h := &hostFiles{v: v, t: t, mf: mf, prefix: ui.NewSignal(""), cache: map[string]tsoDataset{},
		open: ui.NewSignal(""), rows: ui.NewSignalFunc([]string(nil), nil), cursor: ui.NewSignal(""), text: ui.NewSignal(true)}
	mf.files = h
	if a.win == nil { // as in tests: the caller shows h.view
		return h
	}
	v.frame = newWindowFrame(func() *mygo.Window { return v.window })
	v.window = mygo.NewWindow(framed(mygo.WindowOptions{
		Title: i18n.T("Host files · %s", v.title), Width: 1100, Height: 700, MinWidth: 640, MinHeight: 360,
		Content: ui.View(h.view),
	}))
	v.frame.track(v.window)
	v.window.OnClose(func(e *mygo.CloseEvent) {
		if v.closeBlocked() {
			e.PreventDefault()
		}
	})
	v.window.OnClosed(func() { a.update(h.closed) })
	return h
}

// closed forgets the window and cancels its operation.
func (h *hostFiles) closed() {
	h.v.alive = false
	h.v.cancel()
	h.mf.files = nil
}

// blocked is why nothing can be asked of the host now, or empty.
func (h *hostFiles) blocked() string {
	switch {
	case h.v.busy.Get():
		return i18n.T("Wait for the running operation, or cancel it")
	case h.t.s.input != h.mf:
		return i18n.T("The session was reconnected; close this window and open Host files again")
	}
	return transferBlocked(h.t)
}

// run does op off the main thread with the session to itself: typing in the tab
// does not reach the host meanwhile. then runs while the window is open.
func (h *hostFiles) run(what string, op func(ctx context.Context, x *mainframeTransfer) (string, error), then func(error)) {
	if h.blocked() != "" {
		return
	}
	v, a, t := h.v, h.t.app, h.t
	ctx, cancel := context.WithCancel(a.w.ctx)
	x := &mainframeTransfer{status: ui.NewSignal(i18n.T("%s… Typing in the terminal tab is not sent to the host.", plainText(what))),
		busy: ui.NewSignal(true), progress: ui.NewSignal(transferProgress{}), cancel: cancel}
	t.s.inputMu.Lock() // lets input being written finish
	h.mf.busy.Store(true)
	t.s.inputMu.Unlock()
	t.transfer.Set(x)
	v.busy.Set(true)
	v.cancel = cancel
	go func() {
		message, err := op(ctx, x)
		cancel()
		t.app.update(func() {
			h.mf.busy.Store(false)
			x.busy.Set(false)
			if errors.Is(err, context.Canceled) {
				message = strings.TrimSpace(i18n.T("%s %s canceled; see the terminal", message, what))
			} else if err != nil {
				message = strings.TrimSpace(i18n.T("%s %s failed: %s", message, what, err.Error()))
			}
			x.status.Set(plainText(message))
			if message == "" && t.transfer.Peek() == x {
				t.transfer.Set(nil)
			}
			if v.alive {
				v.post(func() {
					v.busy.Set(false)
					then(err)
				})
			}
		})
	}()
}

// show lists what is cached for where the host pane is.
func (h *hostFiles) show() {
	names := h.datasets
	if open := h.open.Peek(); open != "" {
		names = h.cache[open].Members
	}
	if !slices.Contains(names, h.cursor.Peek()) {
		h.cursor.Set("")
	}
	h.rows.Set(slices.Clone(names))
}

// list asks for the datasets under prefix. note is said once it is done.
func (h *hostFiles) list(prefix, note string) {
	prefix = strings.TrimSuffix(strings.ToUpper(strings.TrimSpace(prefix)), ".")
	var names []string
	h.run(i18n.T("Listing %s", prefix), func(ctx context.Context, _ *mainframeTransfer) (string, error) {
		var err error
		names, err = tsoDatasets(ctx, h.mf.host, prefix)
		return note, err
	}, func(err error) {
		if err != nil && note == "" {
			return
		}
		h.datasets, h.listed, h.cache = names, prefix, map[string]tsoDataset{}
		h.open.Set("")
		h.prefix.Set(prefix)
		h.show()
	})
}

// enter opens a dataset, from the cache if it is there.
func (h *hostFiles) enter(dataset, note string) {
	if d, ok := h.cache[dataset]; ok {
		if !d.Sequential {
			h.open.Set(dataset)
			h.cursor.Set("")
			h.show()
		}
		return
	}
	var d tsoDataset
	h.run(i18n.T("Listing %s", dataset), func(ctx context.Context, _ *mainframeTransfer) (string, error) {
		var err error
		d, err = tsoMembers(ctx, h.mf.host, dataset)
		if err == nil && d.Sequential {
			return i18n.T("%s is a sequential dataset: it has no members.", dataset), nil
		}
		return note, err
	}, func(err error) {
		if err != nil {
			return
		}
		h.cache[dataset] = d
		if !d.Sequential {
			h.open.Set(dataset)
			h.show()
		}
	})
}

func (h *hostFiles) up() {
	if open := h.open.Peek(); open != "" {
		h.open.Set("")
		h.cursor.Set(open)
		h.show()
	}
}

// refresh asks the host again for what the pane shows.
func (h *hostFiles) refresh(note string) {
	if open := h.open.Peek(); open != "" {
		delete(h.cache, open)
		h.enter(open, note)
	} else if h.listed != "" {
		h.list(h.listed, note)
	}
}

// selected is the dataset or member the host cursor is on, or "".
func (h *hostFiles) selected() string {
	name, open := h.cursor.Get(), h.open.Get()
	if name == "" || open == "" {
		return name
	}
	return open + "(" + name + ")"
}

// localFile is the path of the file the local cursor is on, or "".
func (h *hostFiles) localFile() string {
	p := h.v.left
	p.rows.Get()
	name := p.cursor.Get()
	for _, e := range p.entries {
		if e.Name == name && (e.isFile() || e.isLink()) {
			return filepath.Join(p.dir, name)
		}
	}
	return ""
}

func (h *hostFiles) say(title, message string) {
	h.v.ask(&filePrompt{title: title, message: message})
}

// transfer moves a file with IND$FILE, then refreshes the side that changed.
func (h *hostFiles) transfer(name, local string, upload bool) {
	title, complete := i18n.K("Download of %s"), i18n.K("Download of %s complete.")
	if upload {
		title, complete = i18n.K("Upload of %s"), i18n.K("Upload of %s complete.")
	}
	cfg := kalium3270.TransferConfig{HostFile: "'" + name + "'", Host: "tso", Text: h.text.Peek()}
	h.run(i18n.T(title, name), func(ctx context.Context, x *mainframeTransfer) (string, error) {
		if err := tsoBlank(ctx, h.mf.host); err != nil {
			return "", err
		}
		var last transferProgress
		report := throttled(func(p transferProgress) {
			h.t.app.update(func() {
				x.progress.Set(p)
				if h.v.alive {
					h.v.post(func() {})
				}
			})
		})
		var sent string
		partial, err := runTransfer(ctx, func(ctx context.Context, cfg kalium3270.TransferConfig) (transferHandle, error) {
			sent = h.mf.host.Snapshot().Text()
			transfer, err := h.mf.host.StartTransfer(ctx, cfg)
			if err != nil {
				return nil, err
			}
			return transfer, nil
		}, cfg, upload, local, func(p transferProgress) { last = p; report(p) })
		h.t.app.update(func() { x.progress.Set(last) })
		if partial != "" {
			return i18n.T("Partial data is in %s.", partial), err
		}
		if err != nil {
			return "", err
		}
		message := i18n.T(complete, name)
		// Leave the session at READY for the next command.
		if _, err := tsoPages(ctx, h.mf.host, sent); err != nil {
			message += " " + errUnrecognized.Error() + "."
		}
		return message, nil
	}, func(err error) {
		if !upload {
			h.v.left.refresh()
			return
		}
		dataset, member, _ := parseHostName(name)
		delete(h.cache, dataset)
		if err == nil && (member != "" && h.open.Peek() == dataset || member == "" && h.open.Peek() == "") {
			h.refresh(i18n.T(complete, name))
		} else {
			h.show()
		}
	})
}

func (h *hostFiles) download() {
	name := h.selected()
	dir := h.v.left.dir
	if name == "" || dir == "" {
		return
	}
	h.v.ask(&filePrompt{title: i18n.T("Download %s", name), message: i18n.T("Local file name in %s", plainText(dir)), asks: true, name: h.cursor.Peek(),
		buttons: []fileButton{{label: i18n.T("Download"), run: func(file string) {
			if !validLocalName(file) {
				h.say(i18n.T("Download"), i18n.T("Enter a single file name"))
				return
			}
			local := filepath.Join(dir, file)
			info, err := os.Lstat(local)
			switch {
			case errors.Is(err, fs.ErrNotExist):
				h.transfer(name, local, false)
			case err != nil:
				h.say(i18n.T("Download"), err.Error())
			case info.IsDir():
				h.say(i18n.T("Download"), i18n.T("A folder has this name"))
			default:
				h.v.ask(&filePrompt{title: i18n.T("Replace local file?"), message: i18n.T("%s already exists. Downloading %s replaces it.", plainText(local), name),
					buttons: []fileButton{{label: i18n.T("Replace"), danger: true, run: func(string) { h.transfer(name, local, false) }}}})
			}
		}}}})
}

func (h *hostFiles) upload() {
	local := h.localFile()
	if local == "" {
		return
	}
	suggested := suggestName(filepath.Base(local))
	if open := h.open.Peek(); open != "" {
		suggested = open + "(" + suggested + ")"
	} else if h.listed != "" {
		suggested = h.listed + "." + suggested
	}
	h.v.ask(&filePrompt{title: i18n.T("Upload %s", plainText(filepath.Base(local))), message: i18n.T("Host dataset, or dataset(member)"), asks: true, name: suggested,
		buttons: []fileButton{{label: i18n.T("Upload"), run: func(typed string) {
			dataset, member, err := parseHostName(typed)
			if err != nil {
				h.say(i18n.T("Upload"), err.Error())
				return
			}
			h.checkUpload(local, dataset, member)
		}}}})
}

// checkUpload asks the host whether the target exists, and asks the user before
// it is replaced. The cache may be old: it is not trusted here.
func (h *hostFiles) checkUpload(local, dataset, member string) {
	name, exists := dataset, false
	if member != "" {
		name += "(" + member + ")"
	}
	h.run(i18n.T("Checking %s", name), func(ctx context.Context, _ *mainframeTransfer) (string, error) {
		d, err := tsoMembers(ctx, h.mf.host, dataset)
		switch {
		case member == "" && err != nil && strings.Contains(err.Error(), "NOT IN CATALOG"):
			return "", nil
		case err != nil:
			return "", err
		case member != "" && d.Sequential:
			return "", errors.New(i18n.T("%s is a sequential dataset: it has no members", dataset))
		}
		exists = member == "" || slices.Contains(d.Members, member)
		return "", nil
	}, func(err error) {
		switch {
		case err != nil:
		case !exists:
			h.transfer(name, local, true)
		default:
			h.v.ask(&filePrompt{title: i18n.T("Replace host data?"), message: i18n.T("%s already exists. Uploading %s replaces it.", name, plainText(filepath.Base(local))),
				buttons: []fileButton{{label: i18n.T("Upload and replace"), danger: true, run: func(string) { h.transfer(name, local, true) }}}})
		}
	})
}

func (h *hostFiles) delete() {
	name := h.selected()
	if name == "" {
		return
	}
	message := i18n.T("Delete %s from the host? This cannot be undone.", name)
	if h.open.Peek() == "" {
		message = i18n.T("Delete the dataset %s from the host, with all its members? This cannot be undone.", name)
	}
	h.v.ask(&filePrompt{title: i18n.T("Delete"), message: message, buttons: []fileButton{{label: i18n.T("Delete"), danger: true, run: func(string) {
		var lines []string
		h.run(i18n.T("Delete of %s", name), func(ctx context.Context, _ *mainframeTransfer) (string, error) {
			var err error
			lines, err = tsoDelete(ctx, h.mf.host, name)
			return "", err
		}, func(err error) {
			dataset, _, _ := parseHostName(name)
			delete(h.cache, dataset)
			if err != nil {
				h.show()
				return
			}
			h.refresh(cmp.Or(strings.Join(strings.Fields(strings.Join(lines, " ")), " "), i18n.T("Delete of %s complete.", name)))
		})
	}}}})
}

// hostButton is disabled, with a tooltip that says why, while reason is not empty.
func hostButton(label, tip string, reason func() string, run func()) {
	ui.Button(label).Tooltip(func() string { return cmp.Or(reason(), tip) }).
		Disabled(func() bool { return reason() != "" }).OnClick(run)
}

func (h *hostFiles) view() {
	v := h.v
	v.c = ui.Current()
	v.a.applyChrome(v.c)
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		if v.frame != nil {
			v.frame.titleBar(func() { ui.Text(i18n.T("Host files · %s", v.title)).Style(paneTitle) })
		}
		ui.Text(i18n.T("Log on in the terminal tab and leave it at TSO READY. This screen types TSO commands into that session.")).
			Style(mutedText, s.Padding(8, 8, 0, 8))
		ui.Box().Style(workspaceStyle).Children(func() {
			ui.Row().Style(fillStyle, s.Gap(8), s.Align(s.Stretch)).Children(func() {
				h.localPane()
				h.hostPane()
			})
		})
		h.t.app.transferBar(h.t)
		h.actions()
	})
	v.promptDialog()
	v.c.Post(func() { v.left.browse("", "") })
}

func (h *hostFiles) localPane() {
	p := h.v.left
	ui.Column().Label(p.label).Style(filesPaneStyle, s.Grow(1), s.Basis(0)).Children(func() {
		ui.Text(p.label).Style(paneTitle, s.Grow(0))
		ui.TextInput(p.path).OnSubmit(func() { p.browse(strings.TrimSpace(p.path.Peek()), "") }).Label(i18n.T("Folder on %s", p.label))
		table := ui.Table(p.rows, func(e sftpEntry) string { return e.Name }, translatedColumns(fileColumns), p.cell).
			Sort(p.order).Select(p.cursor).OnActivate(p.open).RowHeight(26).
			RowLabel(func(e sftpEntry) string { return e.Name }).Label(i18n.T("Files on %s", p.label)).Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		table.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods == 0 && k.Key == ui.KeyBackspace {
				p.up()
				return true
			}
			return false
		})
		table.Rows.SelectionColor(s.Palette.SurfacePressed)
		p.table = table
		ui.Watch(p.order.Get, func(_, _ ui.SortOrder) { p.sort() })
		ui.Text(p.summary).Role(ui.RoleStatus).Style(smallMuted)
	})
}

func (h *hostFiles) hostPane() {
	ui.Column().Label(i18n.T("Host")).Style(filesPaneStyle, s.Grow(1), s.Basis(0)).Children(func() {
		ui.Text(func() string { return cmp.Or(h.open.Get(), i18n.T("Host datasets")) }).Style(paneTitle, s.Grow(0))
		ui.TextInput(h.prefix).Placeholder(i18n.T("Dataset prefix, such as your user ID; Enter lists")).
			OnSubmit(func() { h.list(h.prefix.Peek(), "") }).Label(i18n.T("Dataset prefix"))
		table := ui.Table(h.rows, func(name string) string { return name }, []ui.TableColumn{{Title: i18n.T("Name"), MinWidth: 120}},
			func(name string, _ int) { ui.Text(name).Style(s.SingleLine(true)) }).
			Select(h.cursor).RowHeight(26).OnActivate(func(name string) {
			if h.open.Peek() == "" {
				h.enter(name, "")
			}
		}).RowLabel(func(name string) string { return name }).Label(i18n.T("Host datasets and members")).
			Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
		table.OnKey(func(k ui.KeyEvent) bool {
			if k.Mods == 0 && k.Key == ui.KeyBackspace {
				h.up()
				return true
			}
			return false
		})
		table.Rows.SelectionColor(s.Palette.SurfacePressed)
		ui.Text(func() string {
			if h.open.Get() != "" {
				return i18n.N("%d member", "%d members", len(h.rows.Get()))
			}
			return i18n.N("%d dataset", "%d datasets", len(h.rows.Get()))
		}).Role(ui.RoleStatus).Style(smallMuted)
	})
}

func (h *hostFiles) actions() {
	ui.Row().Style(toolbarStyle, s.Padding(0, 8, 8, 8)).Children(func() {
		onHost := func() string {
			if h.selected() == "" {
				return i18n.T("Select a dataset or member on the host side")
			}
			return ""
		}
		hostButton(i18n.T("Open"), i18n.T("Show the members of the dataset"), func() string {
			switch {
			case h.open.Get() != "":
				return i18n.T("Members cannot be opened")
			case h.cursor.Get() == "":
				return i18n.T("Select a dataset on the host side")
			}
			return h.blocked()
		}, func() { h.enter(h.cursor.Peek(), "") })
		hostButton(i18n.T("Up"), i18n.T("Back to the datasets"), func() string {
			if h.open.Get() == "" {
				return i18n.T("The datasets are shown already")
			}
			return ""
		}, h.up)
		hostButton(i18n.T("Refresh"), i18n.T("Ask the host again"), func() string {
			h.rows.Get()
			if h.listed == "" && h.open.Get() == "" {
				return i18n.T("Enter a dataset prefix and press Enter first")
			}
			return h.blocked()
		}, func() { h.refresh("") })
		hostButton(i18n.T("Download"), i18n.T("Copy the host file to this computer"), func() string { return cmp.Or(h.blocked(), onHost()) }, h.download)
		hostButton(i18n.T("Upload"), i18n.T("Copy the local file to the host"), func() string {
			if h.localFile() == "" {
				return i18n.T("Select a file on this computer")
			}
			return h.blocked()
		}, h.upload)
		hostButton(i18n.T("Delete"), i18n.T("Delete from the host"), func() string { return cmp.Or(h.blocked(), onHost()) }, h.delete)
		ui.Checkbox(h.text, i18n.T("Text (translate characters and line ends)")).Label(i18n.T("Text"))
	})
}

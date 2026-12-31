package native

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

const previewRows = 100

// ibmiData is the data window of an IBM i host: file and query export, and
// spooled files.
type ibmiData struct {
	// v lends the prompts and the window handling of the SFTP screen. Its
	// session is the FTP one. Never call v.closed or v.close.
	v      *filesWindow
	source *ui.Signal[string] // LIBRARY/FILE.MEMBER
	query  *ui.Signal[string]
	status *ui.Signal[string]
	result *ui.Signal[*ibmiResult]
	stop   context.CancelFunc
	done   chan struct{} // closed when the latest operation has cleaned up
}

// ibmiResult is what the last operation read: a table, the list of spooled
// files, or the text of one.
type ibmiResult struct {
	title string
	table *ibmiTable
	keep  []*ui.Signal[bool] // the fields of table to save

	spools []spoolEntry
	spool  []string
	name   string // of the spooled file, to save it as
}

// openIBMiData shows the data window of target, an FTP one.
func (a *nativeApp) openIBMiData(target fileTarget, title string) *ibmiData {
	ctx, cancel := context.WithCancel(a.w.ctx)
	v := &filesWindow{a: a, alive: true, target: target, title: title, ctx: ctx, cancel: cancel,
		session: a.w.newFileSession(a.w.ctx, target),
		prompt:  ui.NewSignal[*filePrompt](nil), answer: ui.NewSignal(""), hostKey: ui.NewSignal[*hostKeyRequest](nil),
		busy: ui.NewSignal(false)}
	v.session.challenge, v.session.ask, v.session.warn = v.askChallenge, v.askSecret, v.warnPlain
	d := &ibmiData{v: v, source: ui.NewSignal(""), query: ui.NewSignal(""), status: ui.NewSignal(""),
		result: ui.NewSignal[*ibmiResult](nil), stop: func() {}}
	if a.win == nil { // as in tests: the caller shows d.view
		return d
	}
	v.frame = newWindowFrame(func() *mygo.Window { return v.window })
	v.window = mygo.NewWindow(framed(mygo.WindowOptions{
		Title: i18n.T("IBM i data · %s", title), Width: 1000, Height: 700, MinWidth: 640, MinHeight: 420,
		Content: ui.View(d.view),
	}))
	v.frame.track(v.window)
	v.window.OnClose(func(e *mygo.CloseEvent) {
		if v.closeBlocked() {
			e.PreventDefault()
		}
	})
	v.window.OnClosed(func() { a.update(d.closed) })
	return d
}

// closed cancels the operation and lets it clean up the host before the
// connections end.
func (d *ibmiData) closed() {
	d.v.alive = false
	d.stop()
	d.v.cancel()
	done := d.done
	go func() {
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		d.v.session.Close()
	}()
}

// run does op off the main thread; then shows its result while the window is
// open. An error may come with a result.
func (d *ibmiData) run(op func(ctx context.Context, progress func(string)) (*ibmiResult, error)) {
	v := d.v
	if v.busy.Peek() {
		return
	}
	ctx, stop := context.WithCancel(v.ctx)
	done := make(chan struct{})
	d.stop, d.done = stop, done
	v.busy.Set(true)
	d.status.Set(i18n.T("Starting…"))
	var last time.Time
	var step string
	progress := func(text string) {
		// Every step shows; the byte count of a download only now and then.
		what, _, _ := strings.Cut(text, "…")
		if what == step && time.Since(last) < 100*time.Millisecond {
			return
		}
		step, last = what, time.Now()
		v.post(func() {
			if v.busy.Peek() {
				d.status.Set(text)
			}
		})
	}
	go func() {
		result, err := op(ctx, progress)
		stop()
		close(done)
		v.post(func() {
			v.busy.Set(false)
			status := ""
			if errors.Is(err, context.Canceled) {
				status = i18n.T("Canceled.")
				if text := strings.TrimSpace(strings.Replace(err.Error(), context.Canceled.Error(), "", 1)); text != "" {
					status += " " + text
				}
			} else if err != nil {
				status = err.Error()
			}
			d.status.Set(plainText(strings.ReplaceAll(status, "\n", " ")))
			if result != nil {
				d.result.Set(result)
			}
		})
	}()
}

func (d *ibmiData) fetch(title string, request ibmiRequest, err error) {
	if err != nil {
		d.status.Set(err.Error())
		return
	}
	d.run(func(ctx context.Context, progress func(string)) (*ibmiResult, error) {
		table, err := d.v.session.ibmiFetch(ctx, request, progress)
		if table == nil {
			return nil, err
		}
		r := &ibmiResult{title: fmt.Sprintf("%s: %s", title, i18n.N("%d record", "%d records", len(table.rows))), table: table}
		for range table.names {
			r.keep = append(r.keep, ui.NewSignal(true))
		}
		return r, err
	})
}

func (d *ibmiData) exportMember() {
	request, err := memberRequest(d.source.Peek())
	d.fetch(strings.ToUpper(strings.TrimSpace(d.source.Peek())), request, err)
}

func (d *ibmiData) runQuery() {
	request, err := queryRequest(d.query.Peek())
	d.fetch(i18n.T("Query"), request, err)
}

func (d *ibmiData) listSpools() {
	d.run(func(ctx context.Context, progress func(string)) (*ibmiResult, error) {
		table, err := d.v.session.ibmiFetch(ctx, spoolListRequest(), progress)
		if table == nil {
			return nil, err
		}
		entries, skipped, bad := spoolEntries(table)
		if bad != nil {
			return nil, errors.Join(bad, err)
		}
		title := i18n.N("%d spooled file", "%d spooled files", len(entries))
		if skipped > 0 {
			title += i18n.T(" (%d with unusual names are not listed)", skipped)
		}
		return &ibmiResult{title: title, spools: entries}, err
	})
}

func (d *ibmiData) openSpool(e spoolEntry) {
	request, err := spoolTextRequest(e)
	if err != nil {
		d.status.Set(err.Error())
		return
	}
	d.run(func(ctx context.Context, progress func(string)) (*ibmiResult, error) {
		table, err := d.v.session.ibmiFetch(ctx, request, progress)
		if table == nil {
			return nil, err
		}
		lines, bad := spoolLines(table)
		if bad != nil {
			return nil, errors.Join(bad, err)
		}
		return &ibmiResult{title: i18n.T("%s %d of job %s: %s", e.name, e.number, e.job, i18n.N("%d line", "%d lines", len(lines))),
			spool: lines, name: e.name}, err
	})
}

// spoolPDF breaks the text every 66 lines, the usual length of a page: the
// text the host returns does not mark them.
func spoolPDF(lines []string) []byte {
	const length = 66
	cols := 80
	for _, line := range lines {
		cols = max(cols, len([]rune(line)))
	}
	var pages [][]string
	for len(lines) > length {
		pages, lines = append(pages, lines[:length]), lines[length:]
	}
	return textPDF(append(pages, lines), cols, length)
}

// save saves what content makes, and says in the status line how that went.
func (d *ibmiData) save(title, name string, content func() ([]byte, error)) {
	v := d.v
	say := func(path string, err error) {
		text := i18n.T("Saved %s", path)
		if err != nil {
			text = i18n.T("%s failed: %s", title, err.Error())
		}
		v.post(func() { d.status.Set(plainText(text)) })
	}
	saveAs(v.window, title, name, content, say, func(path string, replace func() error) {
		v.post(func() {
			v.ask(&filePrompt{title: i18n.T("Replace the file?"), message: i18n.T("%s exists. Its content is lost.", plainText(path)),
				buttons: []fileButton{{label: i18n.T("Replace"), danger: true, run: func(string) {
					go func() { say(path, replace()) }()
				}}}})
		})
	})
}

func (d *ibmiData) view() {
	v := d.v
	v.c = ui.Current()
	v.a.applyChrome(v.c)
	ui.Column().Style(fillStyle, s.Background(s.Palette.Background)).Children(func() {
		if v.frame != nil {
			v.frame.titleBar(func() { ui.Text(i18n.T("IBM i data · %s", v.title)).Style(paneTitle) })
		}
		ui.Column().Style(s.Grow(1), s.MinHeight(0), s.Width(s.Fill), s.Padding(8), s.Gap(8)).Children(func() {
			input := func(value *ui.Signal[string], label, placeholder, button string, run func()) {
				ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
					ui.TextInput(value).Placeholder(placeholder).OnSubmit(run).Label(label).Style(s.Grow(1), s.MinWidth(0))
					ui.Button(button).Disabled(v.busy).OnClick(run)
				})
			}
			input(d.source, i18n.T("File member"), i18n.T("LIBRARY/FILE.MEMBER, such as QIWS/QCUSTCDT"), i18n.T("Load file"), d.exportMember)
			input(d.query, i18n.T("SQL query"), i18n.T("SELECT … (one statement)"), i18n.T("Run query"), d.runQuery)
			ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
				ui.Button(i18n.T("List spooled files")).Disabled(v.busy).OnClick(d.listSpools)
				ui.Text(d.status.Get).Role(ui.RoleStatus).Label(i18n.T("Status")).Style(s.Grow(1), s.MinWidth(0))
				ui.Show(v.busy.Get, func() {
					ui.ProgressBar(func() float64 { return -1 }).Label(i18n.T("Progress")).Style(s.Width(140))
					ui.Button(i18n.T("Cancel")).OnClick(func() { d.stop() })
				})
			})
			ui.DynamicOn(d.result.Get, d.resultView)
		})
	})
	v.promptDialog()
}

func (d *ibmiData) resultView(r *ibmiResult) {
	if r == nil {
		return
	}
	ui.Text(plainText(r.title)).Style(paneTitle, s.Grow(0))
	list := s.Of(s.Grow(1), s.MinHeight(0), s.Width(s.Fill))
	mono := s.Of(s.Font("monospace"), s.FontSize(12), s.SingleLine(true))
	switch {
	case r.table != nil:
		d.tableView(r, list, mono)
	case r.spool != nil:
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Button(i18n.T("Save as text…")).OnClick(func() {
				d.save(i18n.T("Save spooled file as text"), r.name+".txt", func() ([]byte, error) {
					return []byte(strings.Join(r.spool, "\n") + "\n"), nil
				})
			})
			ui.Button(i18n.T("Save as PDF…")).OnClick(func() {
				d.save(i18n.T("Save spooled file as PDF"), r.name+".pdf", func() ([]byte, error) { return spoolPDF(r.spool), nil })
			})
		})
		ui.ScrollView().Style(list).Children(func() {
			// shortcut: a preview; the saved file has every line.
			ui.Text(strings.Join(r.spool[:min(len(r.spool), 500)], "\n")).Style(s.Font("monospace"), s.FontSize(12))
		})
	default:
		ui.ScrollView().Style(list).Children(func() {
			for i, e := range r.spools {
				ui.Row().Style(s.Gap(8), s.Width(s.Fill)).Children(func() {
					ui.Button(i18n.T("Open")).Label(i18n.T("Open spooled file %s", strconv.Itoa(i+1))).Disabled(d.v.busy).
						OnClick(func() { d.openSpool(e) })
					ui.Text(plainText(i18n.T("%s %d · %s · %s · %s pages · %s · %s", e.name, e.number, e.job,
						e.queue, e.pages, e.status, e.created))).Style(s.SingleLine(true), s.Grow(1), s.MinWidth(0))
				})
			}
		})
	}
}

// selected is the table with the checked fields.
func (r *ibmiResult) selected() (*ibmiTable, error) {
	keep := make([]bool, len(r.keep))
	for i, on := range r.keep {
		keep[i] = on.Peek()
	}
	t := r.table.pick(keep)
	if len(t.names) == 0 {
		return nil, errors.New(i18n.T("select at least one field"))
	}
	return t, nil
}

func (d *ibmiData) tableView(r *ibmiResult, list, mono s.Attr) {
	ui.Row().Style(s.Wrap(true), s.Gap(8)).Children(func() {
		for i, name := range r.table.names {
			ui.Checkbox(r.keep[i], plainText(name))
		}
	})
	ui.Row().Style(s.Gap(8)).Children(func() {
		save := func(label, title, name string, write func(*ibmiTable) ([]byte, error)) {
			ui.Button(label).OnClick(func() {
				table, err := r.selected()
				if err != nil {
					d.status.Set(err.Error())
					return
				}
				d.save(title, name, func() ([]byte, error) { return write(table) })
			})
		}
		save(i18n.T("Save as CSV…"), i18n.T("Save as CSV"), "export.csv", tableCSV)
		save(i18n.T("Save as Excel…"), i18n.T("Save as Excel"), "export.xlsx", tableXLSX)
		save(i18n.T("Save as HTML…"), i18n.T("Save as HTML"), "export.html", func(t *ibmiTable) ([]byte, error) { return tableHTML(t), nil })
	})
	ui.ScrollView().Style(list).Children(func() {
		line := func(cells []string) {
			ui.Text(plainText(strings.Join(cells, " │ "))).Style(mono)
		}
		line(r.table.names)
		for _, row := range r.table.rows[:min(len(r.table.rows), previewRows)] {
			cells := make([]string, len(row))
			for i, cell := range row {
				cells[i] = cell.text
			}
			line(cells)
		}
		if len(r.table.rows) > previewRows {
			ui.Text(i18n.T("The first %d records are shown; saving includes all.", previewRows)).Style(smallMuted)
		}
	})
}

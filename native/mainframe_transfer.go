package native

import (
	"cmp"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	kalium3270 "github.com/kaliumsoft/Kalium3270"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// The segments of the dialog's direction.
const (
	transferDownload = iota
	transferUpload
)

var transferHosts = []string{"tso", "vm", "cics"}

// transferForm is what the IND$FILE dialog edits.
type transferForm struct {
	t                          *tab
	direction, host            *ui.Signal[int] // the chosen segment
	hostFile                   *ui.Signal[string]
	uploadFrom, downloadTo     *ui.Signal[string]
	text, appendToHost, saving *ui.Signal[bool]
}

// mainframeTransfer is the IND$FILE transfer a tab shows. Its signals belong
// to the main thread.
type mainframeTransfer struct {
	status   *ui.Signal[string]
	busy     *ui.Signal[bool]
	progress *ui.Signal[transferProgress]
	cancel   context.CancelFunc
}

// transferHandle is the part of a *kalium3270.Transfer that is used here.
type transferHandle interface {
	Bytes() int64
	Updates() <-chan struct{}
	Done() <-chan struct{}
	Err() error
}

// runTransfer moves the file at local to or from the host, as upload says, and
// blocks. A download replaces local only once it completed; partial names the
// file that holds what an unfinished one received.
func runTransfer(ctx context.Context, start func(context.Context, kalium3270.TransferConfig) (transferHandle, error),
	cfg kalium3270.TransferConfig, upload bool, local string, progress func(transferProgress)) (partial string, err error) {
	var file *os.File
	var size uint64
	if upload {
		// Checked before opening: opening a pipe would block.
		info, err := os.Stat(local)
		if err != nil {
			return "", err
		}
		if !info.Mode().IsRegular() {
			return "", errors.New(i18n.T("This is not a regular file"))
		}
		if file, err = os.Open(local); err != nil {
			return "", err
		}
		defer file.Close()
		size, cfg.Source = uint64(info.Size()), io.Reader(file)
	} else {
		if file, err = os.CreateTemp(filepath.Dir(local), filepath.Base(local)+".partial-*"); err != nil {
			return "", err
		}
		cfg.Destination = file
		defer func() {
			if err == nil {
				return
			}
			info, statErr := file.Stat()
			_ = file.Close()
			if statErr != nil {
				// Closed already: ask by name.
				info, statErr = os.Stat(file.Name())
			}
			if statErr == nil && info.Size() == 0 {
				_ = os.Remove(file.Name())
			} else {
				partial = file.Name()
			}
		}()
	}
	t, err := start(ctx, cfg)
	if err != nil {
		return "", err
	}
	report := func() { progress(transferProgress{Bytes: uint64(t.Bytes()), Size: size}) }
	// A closed session ends the transfer too.
	for done := false; !done; {
		select {
		case <-t.Updates():
		case <-t.Done():
			done = true
		}
		report()
	}
	if err = t.Err(); err != nil || upload {
		return "", err
	}
	if err = file.Sync(); err != nil {
		return "", err
	}
	if err = file.Close(); err != nil {
		return "", err
	}
	return "", os.Rename(file.Name(), local)
}

// pickTransferOpen shows the system's open dialog, and blocks.
func pickTransferOpen(parent *mygo.Window) (string, error) {
	paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: i18n.T("File to upload")})
	if err != nil || len(paths) == 0 {
		return "", err
	}
	return paths[0], nil
}

// pickTransferSave shows the system's save dialog, and blocks.
func pickTransferSave(parent *mygo.Window) (string, error) {
	return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: parent, Title: i18n.T("Save download as")})
}

// transferBlocked is why t cannot start a transfer, or empty.
func transferBlocked(t *tab) string {
	if t.closed.Get() {
		return i18n.T("The session has ended; reconnect to transfer files")
	}
	if x := t.transfer.Get(); x != nil && x.busy.Get() {
		return i18n.T("A transfer is already running in this session")
	}
	return ""
}

func (a *nativeApp) openTransfer(t *tab) {
	a.transferring.Set(&transferForm{t: t,
		direction: ui.NewSignal(transferDownload), hostFile: ui.NewSignal(""), host: ui.NewSignal(0),
		uploadFrom: ui.NewSignal(""), downloadTo: ui.NewSignal(""),
		text: ui.NewSignal(false), appendToHost: ui.NewSignal(false), saving: ui.NewSignal(false)})
}

func (a *nativeApp) chooseTransferFile(f *transferForm) {
	pick, path := a.pickTransferSave, f.downloadTo
	if f.direction.Peek() == transferUpload {
		pick, path = a.pickTransferOpen, f.uploadFrom
	}
	window := a.win
	f.saving.Set(true)
	go func() {
		chosen, err := pick(window)
		a.update(func() {
			f.saving.Set(false)
			if err != nil {
				a.report(err)
			} else if chosen != "" {
				path.Set(chosen)
			}
		})
	}()
}

func (a *nativeApp) transferDialog() {
	ui.DialogFor(a.transferring, func(f *transferForm, panel ui.Element) {
		panel.Label(i18n.T("IND$FILE transfer")).Style(s.Width(460), s.Gap(12))
		ui.Text(i18n.T("IND$FILE transfer")).Style(titleStyle)
		ui.Text(i18n.T("The session must be at an unlocked IND$FILE command prompt (TSO READY).")).Style(mutedText)
		ui.Segmented(f.direction, i18n.T("Download"), i18n.T("Upload")).Label(i18n.T("Direction"))
		ui.TextInput(f.hostFile).Placeholder(i18n.T("Host file name")).Label(i18n.T("Host file name"))
		ui.Segmented(f.host, transferHosts...).Label(i18n.T("Host type"))
		ui.Checkbox(f.text, i18n.T("Text (translate characters and line ends)")).Label(i18n.T("Text"))
		upload := func() bool { return f.direction.Get() == transferUpload }
		path := func() string {
			if upload() {
				return f.uploadFrom.Get()
			}
			return f.downloadTo.Get()
		}
		ui.Show(upload, func() { ui.Checkbox(f.appendToHost, i18n.T("Append to the host file")).Label(i18n.T("Append")) })
		ui.Row().Style(s.Gap(8)).Children(func() {
			ui.Button(i18n.T("Choose file…")).Disabled(f.saving).Tooltip(func() string {
				if f.saving.Get() {
					return i18n.T("The file dialog is open")
				}
				return i18n.T("Choose the local file")
			}).OnClick(func() { a.chooseTransferFile(f) })
			ui.Text(func() string { return cmp.Or(path(), i18n.T("No local file chosen")) }).
				Style(smallMuted, s.Grow(1), s.MinWidth(0), s.BreakAll(true))
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button(i18n.T("Cancel")).OnClick(func() { a.transferring.Set(nil) })
			reason := func() string {
				switch blocked := transferBlocked(f.t); {
				case blocked != "":
					return blocked
				case strings.TrimSpace(f.hostFile.Get()) == "":
					return i18n.T("Enter the host file name")
				case path() == "":
					return i18n.T("Choose a local file")
				}
				return ""
			}
			ui.PrimaryButton(i18n.T("Start")).Label(i18n.T("Start transfer")).Tooltip(func() string { return cmp.Or(reason(), i18n.T("Start the transfer")) }).
				Disabled(func() bool { return reason() != "" }).OnClick(func() { a.confirmTransfer(f) })
		})
	})
}

// confirmTransfer starts what f describes, asking first if it may replace data
// on the host.
func (a *nativeApp) confirmTransfer(f *transferForm) {
	upload := f.direction.Peek() == transferUpload
	cfg := kalium3270.TransferConfig{HostFile: strings.TrimSpace(f.hostFile.Peek()), Host: transferHosts[f.host.Peek()],
		Text: f.text.Peek(), Append: upload && f.appendToHost.Peek()}
	local := f.downloadTo.Peek()
	if upload {
		local = f.uploadFrom.Peek()
	}
	a.transferring.Set(nil)
	run := func() { a.runMainframeTransfer(f.t, cfg, upload, local) }
	if upload && !cfg.Append {
		a.ask(&confirmRequest{title: i18n.T("Replace host data?"), ok: i18n.T("Upload and replace"), destructive: true,
			message: i18n.T("Uploading %s replaces %s on the host if it exists.", filepath.Base(local), cfg.HostFile), onOK: run})
		return
	}
	run()
}

func (a *nativeApp) runMainframeTransfer(t *tab, cfg kalium3270.TransferConfig, upload bool, local string) {
	mainframe, ok := t.s.input.(*mainframeTerminal)
	if !ok || transferBlocked(t) != "" {
		return
	}
	ctx, cancel := context.WithCancel(a.w.ctx)
	starting, complete, canceled, failed := i18n.K("Downloading %s…"), i18n.K("Download of %s complete"), i18n.K("Download canceled"), i18n.K("Download failed: %s")
	if upload {
		starting, complete, canceled, failed = i18n.K("Uploading %s…"), i18n.K("Upload of %s complete"), i18n.K("Upload canceled"), i18n.K("Upload failed: %s")
	}
	x := &mainframeTransfer{status: ui.NewSignal(i18n.T(starting, plainText(cfg.HostFile))), busy: ui.NewSignal(true),
		progress: ui.NewSignal(transferProgress{}), cancel: cancel}
	t.transfer.Set(x)
	go func() {
		defer cancel()
		var last transferProgress
		report := throttled(func(p transferProgress) { a.update(func() { x.progress.Set(p) }) })
		partial, err := runTransfer(ctx, func(ctx context.Context, cfg kalium3270.TransferConfig) (transferHandle, error) {
			transfer, err := mainframe.host.StartTransfer(ctx, cfg)
			if err != nil {
				return nil, err
			}
			return transfer, nil
		}, cfg, upload, local, func(p transferProgress) { last = p; report(p) })
		a.update(func() {
			x.busy.Set(false)
			x.progress.Set(last) // throttled may have dropped it
			status := i18n.T(complete, cfg.HostFile)
			if errors.Is(err, context.Canceled) {
				status = i18n.T(canceled)
			} else if err != nil {
				status = i18n.T(failed, err.Error())
			}
			if partial != "" {
				status += i18n.T(". Partial data is in %s", partial)
			}
			x.status.Set(plainText(status))
		})
	}()
}

// transferBar shows the progress and the result of t's transfer.
func (a *nativeApp) transferBar(t *tab) {
	ui.Dynamic(func() {
		x := t.transfer.Get()
		if x == nil {
			return
		}
		ui.Row().Style(toolbarStyle, s.Padding(6), s.Gap(8), s.NoShrink(true)).Children(func() {
			ui.Text(x.status).Role(ui.RoleStatus).Style(s.Grow(1), s.MinWidth(0), s.BreakAll(true))
			ui.Show(func() bool { return x.progress.Get().Bytes > 0 }, func() {
				ui.Text(func() string { return i18n.T("%s transferred", fileSize(x.progress.Get().Bytes)) }).Style(smallMuted)
			})
			ui.Show(func() bool { return x.busy.Get() && x.progress.Get().Size > 0 }, func() {
				ui.ProgressBar(func() float64 {
					p := x.progress.Get()
					return min(float64(p.Bytes)/float64(max(p.Size, 1)), 1)
				}).Label(i18n.T("Transfer progress")).Style(s.Width(100))
			})
			ui.Show(x.busy, func() {
				ui.Button(i18n.T("Cancel")).Label(i18n.T("Cancel transfer")).OnClick(x.cancel)
			}, func() {
				ui.Button(i18n.T("Dismiss")).Label(i18n.T("Dismiss transfer")).OnClick(func() { t.transfer.Set(nil) })
			})
		})
	})
}

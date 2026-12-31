package native

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

type linkDownload struct {
	a                        *nativeApp
	target                   fileTarget
	title, name, cwd, folder string
	status                   *ui.Signal[string]
	busy                     *ui.Signal[bool]
	progress                 *ui.Signal[transferProgress]
	path                     string
	cancel                   context.CancelFunc
}

func (a *nativeApp) downloading() bool {
	return slices.ContainsFunc(a.downloads.Peek(), func(d *linkDownload) bool { return d.busy.Peek() })
}

func (a *nativeApp) startDownload(target fileTarget, title, name, cwd, folder string) {
	d := &linkDownload{a: a, target: target, title: title, name: name, cwd: cwd, folder: folder,
		status: ui.NewSignal(i18n.T("Connecting…")), busy: ui.NewSignal(true), progress: ui.NewSignal(transferProgress{})}
	a.downloads.Set(append(slices.Clone(a.downloads.Peek()), d))
	d.start(nil)
}

func (d *linkDownload) dismiss() {
	d.a.downloads.Set(slices.DeleteFunc(slices.Clone(d.a.downloads.Peek()), func(o *linkDownload) bool { return o == d }))
}

func (d *linkDownload) start(shared *fileSession) {
	ctx, cancel := context.WithCancel(d.a.w.ctx)
	d.cancel = cancel
	d.busy.Set(true)
	d.status.Set(i18n.T("Connecting…"))
	d.progress.Set(transferProgress{})
	d.path = ""
	f := shared
	loginNeeded := false
	if f == nil {
		f = d.a.newDownloadSession(ctx, d.target)
		f.secrets = d.a.typedPasswords(d.target)
		// Interactive login belongs to the existing SFTP window.
		f.challenge = func(context.Context, string, bool) (string, bool) { loginNeeded = true; return "", false }
		f.ask = f.challenge
	}
	go func() {
		defer cancel()
		if shared == nil {
			defer f.Close()
		}
		full, entry, err := findRemote(f, d.name, d.cwd)
		if err == nil && ctx.Err() != nil {
			err = ctx.Err()
		}
		if err == nil && entry.IsDir {
			d.a.update(func() {

				v := d.a.openFiles(d.target, d.title)
				v.left.start = d.folder
				v.whenListed(func() { v.right.browse(full, "") })
				d.busy.Set(false)
				d.dismiss()
			})
			return
		}
		var key *hostKeyError
		if ctx.Err() == nil && (loginNeeded || errors.As(err, &key) || errors.Is(err, errSeparate)) {
			d.a.update(func() {
				d.waitForFiles()
			})
			return
		}
		var saved string
		if err == nil && !entry.isFile() {
			err = errors.New(i18n.T("This is not a regular file"))
		}
		if err == nil {
			d.a.update(func() { d.status.Set(i18n.T("Downloading…")) })
			report := throttled(func(p transferProgress) { d.a.update(func() { d.progress.Set(p) }) })
			var received uint64
			saved, err = downloadUnique(ctx, f, full, d.folder, entry.Name, func(n int) error {
				received += uint64(n)
				report(transferProgress{Bytes: received, Size: entry.Size})
				return ctx.Err()
			})
		}
		d.a.update(func() {
			d.busy.Set(false)
			if err != nil {
				if errors.Is(err, context.Canceled) {
					d.status.Set(i18n.T("Download canceled"))
				} else {
					d.status.Set(plainText(err.Error()))
				}
				return
			}
			d.path = saved
			d.status.Set(i18n.T("Downloaded %s", plainText(filepath.Base(saved))))
		})
	}()
}

// Keep the row cancelable while the file window handles authentication or trust.
func (d *linkDownload) waitForFiles() {
	ctx, cancel := context.WithCancel(d.a.w.ctx)
	d.cancel = cancel
	d.status.Set(i18n.T("Waiting for the SFTP connection…"))
	v := d.a.openFiles(d.target, d.title)
	stop := context.AfterFunc(v.ctx, func() {
		d.a.update(func() {
			if ctx.Err() == nil {
				cancel()
				d.busy.Set(false)
				d.status.Set(i18n.T("SFTP window closed"))
			}
		})
	})
	d.cancel = func() { cancel(); stop(); d.busy.Set(false); d.status.Set(i18n.T("Download canceled")) }
	v.whenListed(func() {
		if ctx.Err() != nil {
			return
		}
		cancel()
		stop()
		d.start(v.session)
	})
}

// Publish with a hard link so even simultaneous downloads cannot replace an existing file.
func downloadUnique(ctx context.Context, f *fileSession, remote, folder, name string, count func(int) error) (string, error) {
	if !validLocalName(name) {
		return "", fmt.Errorf(i18n.T("%q cannot be used as a name here"), name)
	}
	temp, err := os.CreateTemp(folder, ".kaliumterm-download-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(temp.Name())
	mode, err := f.download(remote, temp, count)
	if err == nil {
		err = temp.Sync()
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err == nil && mode != 0 {
		err = os.Chmod(temp.Name(), os.FileMode(mode))
	}
	if err != nil {
		return "", err
	}
	ext := filepath.Ext(name)
	stem := strings.TrimSuffix(name, ext)
	for i := 0; ; i++ {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		candidate := name
		if i > 0 {
			candidate = fmt.Sprintf("%s (%d)%s", stem, i, ext)
		}
		target := filepath.Join(folder, candidate)
		if err := os.Link(temp.Name(), target); errors.Is(err, os.ErrExist) {
			continue
		} else if err != nil {
			// Filesystems such as FAT lack hard links. Exclusive creation still prevents replacement.
			out, createErr := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
			if errors.Is(createErr, os.ErrExist) {
				continue
			}
			if createErr != nil {
				return "", createErr
			}
			source, copyErr := os.Open(temp.Name())
			if copyErr == nil {
				_, copyErr = io.Copy(out, countingReader{source, func(int) error { return ctx.Err() }})
				source.Close()
			}
			if copyErr == nil {
				copyErr = out.Sync()
			}
			if copyErr == nil && mode != 0 {
				copyErr = out.Chmod(os.FileMode(mode))
			}
			copyErr = errors.Join(copyErr, out.Close())
			if copyErr != nil {
				os.Remove(target)
				return "", copyErr
			}
		}
		return target, nil
	}
}

func (a *nativeApp) downloadBar() {
	ui.For(a.downloads, func(d *linkDownload) *linkDownload { return d }, func(d *linkDownload) {
		ui.Row().Style(toolbarStyle, s.Padding(6), s.Gap(8)).Children(func() {
			ui.Column().Style(s.Grow(1), s.MinWidth(0)).Children(func() {
				ui.Text(plainText(d.name)).Style(s.BreakAll(true))
				ui.Text(d.status).Role(ui.RoleStatus)
				ui.Text(plainText(d.folder)).Style(smallMuted, s.BreakAll(true))
			})
			ui.Show(d.busy, func() {
				ui.Text(func() string { p := d.progress.Get(); return fileSize(p.Bytes) + " / " + fileSize(p.Size) })
				ui.ProgressBar(func() float64 {
					p := d.progress.Get()
					if p.Size == 0 {
						return -1
					}
					return min(float64(p.Bytes)/float64(p.Size), 1)
				}).Label(i18n.T("Download progress")).Style(s.Width(100))
				ui.Button(i18n.T("Cancel")).OnClick(d.cancel)
			}, func() {
				if d.path != "" {
					ui.Button(i18n.T("Show in folder")).OnClick(func() { mygo.Shell.ShowItemInFolder(d.path) })
				} else {
					ui.Button(i18n.T("Retry")).OnClick(func() { d.start(nil) })
				}
				ui.Button(i18n.T("Dismiss")).OnClick(d.dismiss)
			})
		})
	})
}

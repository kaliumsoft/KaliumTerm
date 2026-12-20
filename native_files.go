package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
)

// filesRequest opens the SFTP files dialog for a host.
type filesRequest struct {
	target fileTarget
	title  string
}

func (a *nativeApp) openFiles(target fileTarget, title string) {
	a.files.Set(&filesRequest{target: target, title: title})
}

// validateFilename accepts a single file or folder name.
func validateFilename(name string) error {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\x00") {
		return fmt.Errorf("Enter a single file or folder name")
	}
	return nil
}

// filePrompt is the question the files dialog asks in place: a name for a
// new folder or a rename, or a confirmation.
type filePrompt struct {
	message string
	// name is the field's first value, for prompts that ask for a name.
	name    string
	asks    bool
	ok      string
	confirm func(name string)
}

type filesView struct {
	a       *nativeApp
	request *filesRequest
	dir     *ui.Signal[string]
	path    *ui.Signal[string]
	status  *ui.Signal[string]
	entries *ui.Signal[[]sftpEntry]
	prompt  *ui.Signal[*filePrompt]
	answer  *ui.Signal[string]
	// generation counts listings, so that a slow one shows only while it
	// is the latest, and none once the dialog closed.
	generation int
	alive      bool
	ctx        context.Context
}

func (v *filesView) filePath(name string) string {
	return strings.TrimSuffix(v.dir.Peek(), "/") + "/" + name
}

// run does op off the main thread and then done on it, while the dialog
// shows.
func (v *filesView) run(op func(ctx context.Context) error, done func(err error)) {
	c := ui.Current()
	go func() {
		err := op(v.ctx)
		c.Post(func() {
			if v.alive {
				done(err)
			}
		})
	}()
}

func (v *filesView) browse(path string) {
	v.generation++
	generation := v.generation
	v.prompt.Set(nil) // a pending confirmation names the folder being left
	v.status.Set("Loading…")
	v.entries.Set(nil)
	var current string
	var entries []sftpEntry
	v.run(func(ctx context.Context) error {
		var err error
		current, entries, err = v.a.w.listFiles(ctx, v.request.target, path)
		return err
	}, func(err error) {
		if generation != v.generation {
			return
		}
		if err != nil {
			v.status.Set(err.Error())
			return
		}
		v.dir.Set(current)
		v.path.Set(current)
		v.status.Set("")
		v.entries.Set(entries)
	})
}

// act runs a change of the remote files, then lists the folder again.
func (v *filesView) act(op func(ctx context.Context) error) {
	v.run(op, func(err error) {
		if err != nil {
			v.status.Set(err.Error())
			return
		}
		v.browse(v.dir.Peek())
	})
}

func (v *filesView) ask(p *filePrompt) {
	v.answer.Set(p.name)
	v.prompt.Set(p)
}

func (v *filesView) download(name string) {
	remote := v.filePath(name)
	win := v.a.win
	c := ui.Current()
	go func() {
		path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, Title: "Download " + name, DefaultPath: filepath.Base(strings.ReplaceAll(name, "\\", "/"))})
		if err != nil || path == "" {
			if err != nil {
				c.Post(func() { v.status.Set(err.Error()) })
			}
			return
		}
		c.Post(func() { v.status.Set("Downloading " + name + "…") })
		err = downloadTo(v.ctx, v.a.w, v.request.target, remote, path)
		c.Post(func() {
			if !v.alive {
				return
			}
			if err != nil {
				v.status.Set(err.Error())
				return
			}
			v.status.Set("Downloaded " + name)
		})
	}()
}

// downloadTo saves a remote file at path, replacing it only once the
// download completed.
func downloadTo(ctx context.Context, w *workspace, target fileTarget, remote, path string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".kyroterm-download-*")
	if err != nil {
		return err
	}
	temp := file.Name()
	err = w.downloadFile(ctx, target, remote, file)
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		err = os.Rename(temp, path)
	}
	if err != nil {
		_ = os.Remove(temp)
	}
	return err
}

func (v *filesView) upload() {
	win := v.a.win
	c := ui.Current()
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Title: "Upload file"})
		c.Post(func() {
			if !v.alive {
				return
			}
			if err != nil {
				v.status.Set(err.Error())
				return
			}
			if len(paths) == 0 {
				return
			}
			local := paths[0]
			name := filepath.Base(local)
			if err := validateFilename(name); err != nil {
				v.status.Set(err.Error())
				return
			}
			dir, remote := v.dir.Peek(), v.filePath(name)
			v.ask(&filePrompt{message: "Upload " + name + " to " + dir + "? An existing file with the same name will be replaced.", ok: "Upload",
				confirm: func(string) {
					v.status.Set("Uploading " + name + "…")
					v.act(func(ctx context.Context) error {
						file, err := os.Open(local)
						if err != nil {
							return err
						}
						defer file.Close()
						return v.a.w.uploadFile(ctx, v.request.target, remote, file)
					})
				}})
		})
	}()
}

func (a *nativeApp) filesDialog() {
	ui.DialogFor(a.files, func(request *filesRequest, panel ui.Element) {
		panel.Label("SFTP · " + request.title).Style(dialogWide)
		ctx, cancel := context.WithCancel(a.w.ctx)
		v := &filesView{a: a, request: request, dir: ui.NewSignal("."), path: ui.NewSignal("."), status: ui.NewSignal("Loading…"),
			entries: ui.NewSignalFunc([]sftpEntry(nil), nil), prompt: ui.NewSignal[*filePrompt](nil),
			answer: ui.NewSignal(""), alive: true, ctx: ctx}
		ui.OnCleanup(func() {
			v.alive = false
			v.generation++
			cancel()
		})
		ui.Text("SFTP · " + request.title).Style(titleStyle)
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Button("Up").Label("Parent folder").OnClick(func() { v.browse(v.filePath("..")) })
			ui.TextInput(v.path).OnSubmit(func() { v.browse(v.path.Peek()) }).
				Label("Remote directory").Style(s.Grow(1), s.MinWidth(160))
			ui.Button("Open").Label("Open folder").OnClick(func() { v.browse(v.path.Peek()) })
		})
		ui.Row().Style(toolbarStyle).Children(func() {
			ui.Button("Upload file").OnClick(v.upload)
			ui.Button("New folder").OnClick(func() {
				v.ask(&filePrompt{message: "Folder name", asks: true, ok: "Create", confirm: func(name string) {
					if err := validateFilename(name); err != nil {
						v.status.Set(err.Error())
						return
					}
					remote := v.filePath(name)
					v.act(func(ctx context.Context) error { return v.a.w.makeDirectory(ctx, request.target, remote) })
				}})
			})
		})
		ui.Show(func() bool { return v.prompt.Get() != nil }, func() {
			p := v.prompt.Peek()
			ui.Row().Style(toolbarStyle, s.Padding(8), s.Radius(8), s.Background(s.Palette.Surface)).Children(func() {
				ui.Text(p.message).Style(s.MaxWidth(420))
				finish := func() {
					v.prompt.Set(nil)
					p.confirm(strings.TrimSpace(v.answer.Peek()))
				}
				if p.asks {
					ui.TextInput(v.answer).OnSubmit(finish).Label(p.message).Style(s.Grow(1), s.MinWidth(140)).Focus()
				}
				ui.Button("Cancel").Label("Cancel " + strings.ToLower(p.ok)).OnClick(func() { v.prompt.Set(nil) })
				ui.PrimaryButton(p.ok).OnClick(finish)
			})
		})
		ui.Show(func() bool { return v.status.Get() != "" }, func() {
			ui.Text(v.status).Role(ui.RoleStatus).Style(mutedText)
		})
		ui.ScrollView().Style(listBox).Children(func() {
			ui.Column().Children(func() {
				ui.Dynamic(func() {
					entries := v.entries.Get()
					loading := v.status.Get() == "Loading…"
					ui.Untrack(func() struct{} { v.rows(entries, loading); return struct{}{} })
				})
			})
		})
		ui.Row().Style(buttonRow).Children(func() {
			ui.Button("Close").Label("Close files").OnClick(func() { a.files.Set(nil) })
		})
		ui.Current().Post(func() { v.browse(".") })
	})
}

func (v *filesView) rows(entries []sftpEntry, loading bool) {
	shown := 0
	for _, entry := range entries {
		name := entry.Name
		if name == "" || name == "." || name == ".." || strings.Contains(name, "/") {
			continue
		}
		shown++
		ui.Row().Style(recordStyle).Children(func() {
			ui.Column().Style(recordText).Children(func() {
				ui.Text(name).Style(s.FontWeight(s.Semibold))
				if entry.IsDir {
					ui.Text("Folder").Style(smallMuted)
				} else {
					ui.Text(fmt.Sprintf("%d bytes", entry.Size)).Style(smallMuted)
				}
			})
			if entry.IsDir {
				ui.Button("Open").Label("Open " + name).OnClick(func() { v.browse(v.filePath(name)) })
			} else {
				ui.Button("Download").Label("Download " + name).OnClick(func() { v.download(name) })
			}
			ui.Button("Rename").Label("Rename " + name).OnClick(func() {
				from := v.filePath(name)
				v.ask(&filePrompt{message: "New name", name: name, asks: true, ok: "Rename", confirm: func(next string) {
					if next == "" || next == name {
						return
					}
					if err := validateFilename(next); err != nil {
						v.status.Set(err.Error())
						return
					}
					to := v.filePath(next)
					v.act(func(ctx context.Context) error { return v.a.w.renameFile(ctx, v.request.target, from, to) })
				}})
			})
			ui.Button("Delete").Label("Delete " + name).OnClick(func() {
				remote, directory := v.filePath(name), entry.IsDir
				v.ask(&filePrompt{message: "Delete " + name + " from the remote host?", ok: "Delete", confirm: func(string) {
					v.act(func(ctx context.Context) error { return v.a.w.removeFile(ctx, v.request.target, remote, directory) })
				}})
			})
		})
	}
	if shown == 0 && !loading {
		ui.Text("Empty folder").Style(mutedText, s.Padding(8, 0))
	}
}

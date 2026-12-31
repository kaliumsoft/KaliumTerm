package native

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/transfer"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

func clipboardPNG(d transfer.Data) ([]byte, bool, error) {
	// MyGo converts native Windows bitmaps, macOS TIFF, and Linux image MIME data to PNG.
	for _, item := range d.Items() {
		for _, format := range item.Formats() {
			if format == transfer.PNG {
				image, err := item.Read(transfer.PNG)
				return image, true, err
			}
		}
	}
	return nil, false, nil
}

func (a *nativeApp) pasteImage(t *tab, image []byte) {
	if t.term == nil || !t.info.Interactive {
		a.report(errors.New(i18n.T("paste image is unavailable in this session")))
		return
	}
	term := t.term
	local := t.s.local
	shell := t.s.reconnect.localShell
	if shell == "" && local && runtime.GOOS == "windows" {
		shell = "cmd.exe"
	}
	var files *fileSession
	if !local {
		target, ok := a.sessionFiles(t)
		if !ok {
			a.report(errors.New(i18n.T("image paste requires a local shell or SSH session")))
			return
		}
		secrets := a.typedPasswords(target)
		if t.s.prepared.nativeSSH != nil {
			target.SessionID = t.info.ID
		}
		files = a.w.newFileSession(a.w.ctx, target)
		files.secrets = secrets
		files.challenge = func(ctx context.Context, message string, echo bool) (string, bool) {
			q := &challenge{message, echo, make(chan *string, 1)}
			a.update(func() {
				if a.tab(t.id) == t && !t.closed.Peek() && ctx.Err() == nil {
					t.challenge.Set(q)
				} else {
					q.reply <- nil
				}
			})
			defer a.update(func() {
				if t.challenge.Peek() == q {
					t.challenge.Set(nil)
				}
			})
			select {
			case answer := <-q.reply:
				if answer != nil {
					return *answer, true
				}
			case <-ctx.Done():
			}
			return "", false
		}
		files.ask = func(ctx context.Context, prompt string, again bool) (string, bool) {
			if again {
				prompt = i18n.T("That was not accepted. %s", prompt)
			}
			return files.challenge(ctx, prompt, false)
		}
	}
	status := i18n.T("Uploading image…")
	if local {
		status = i18n.T("Saving image…")
	}
	a.notice.Set(status)
	go func() {
		var name, folder string
		var err error
		if local {
			folder, err = os.MkdirTemp("", "kaliumterm-paste-*")
			if err == nil {
				name = filepath.Join(folder, storage.NewRecordID()+".png")
				err = os.WriteFile(name, image, 0o600)
			}
		} else {
			defer files.Close()
			name, err = uploadImage(files, image)
		}
		a.update(func() {
			if a.notice.Peek() == status {
				a.notice.Set("")
			}
			if err != nil {
				if folder != "" {
					_ = os.RemoveAll(folder)
				}
				a.report(fmt.Errorf(i18n.T("paste image: %w"), err))
				return
			}
			if a.tab(t.id) == t && t.term == term && !t.closed.Peek() {
				term.Paste(shellQuotePath(name, shell))
			} else if folder != "" {
				_ = os.RemoveAll(folder)
			}
		})
	}()
}

func uploadImage(files *fileSession, image []byte) (string, error) {
	dir := path.Join("/tmp", "kaliumterm-paste-"+storage.NewRecordID())
	name := path.Join(dir, storage.NewRecordID()+".png")
	err := files.run(dir, func(client remoteClient) error {
		if err := client.Mkdir(dir); err != nil {
			return err
		}
		if err := client.SetMode(dir, 0o700); err != nil {
			_ = client.Remove(dir, true)
			return err
		}
		if err := client.Upload(name, bytes.NewReader(image), 0o600); err != nil {
			_ = client.Remove(dir, true)
			return err
		}
		return nil
	})
	return name, err
}

func shellQuotePath(name, shell string) string {
	base := strings.ToLower(filepath.Base(shell))
	switch {
	case runtime.GOOS == "windows" && base == "cmd.exe":
		return `"` + strings.ReplaceAll(name, `"`, `""`) + `"`
	case strings.Contains(base, "powershell") || strings.HasPrefix(base, "pwsh"):
		return "'" + strings.ReplaceAll(name, "'", "''") + "'"
	default:
		return "'" + strings.ReplaceAll(name, "'", "'\\''") + "'"
	}
}

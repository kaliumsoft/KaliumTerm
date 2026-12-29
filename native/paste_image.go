package native

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/egoist/mygo/transfer"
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
		a.report(fmt.Errorf("paste image is unavailable in this session"))
		return
	}
	file, err := os.CreateTemp("", "kaliumterm-paste-*.png")
	if err != nil {
		a.report(fmt.Errorf("save pasted image: %w", err))
		return
	}
	local := file.Name()
	if _, err = file.Write(image); err == nil {
		err = file.Close()
	} else {
		_ = file.Close()
	}
	if err != nil {
		_ = os.Remove(local)
		a.report(fmt.Errorf("save pasted image: %w", err))
		return
	}
	term := t.term
	if t.s.local {
		shell := t.s.reconnect.localShell
		if shell == "" && runtime.GOOS == "windows" {
			shell = "cmd.exe"
		}
		term.Paste(shellQuotePath(local, shell))
		return // local shells need the file after the paste
	}
	target, ok := a.sessionFiles(t)
	if !ok {
		_ = os.Remove(local)
		a.report(fmt.Errorf("image paste requires a local shell or SSH session"))
		return
	}
	if t.s.prepared.nativeSSH != nil {
		target.SessionID = t.info.ID
	}
	files := a.openFiles(target, t.title.Peek())
	stopCleanup := context.AfterFunc(files.ctx, func() { _ = os.Remove(local) })
	files.whenListed(func() {
		stopCleanup()
		dir := term.Dir()
		if dir == "" {
			dir = files.right.dir
		}
		go func(dir string) {
			defer os.Remove(local)
			var remoteDir string
			err := files.session.run(dir, func(client *sftpClient) error {
				var err error
				remoteDir, err = client.RealPath(dir)
				return err
			})
			if err == nil {
				remote := path.Join(remoteDir, filepath.Base(local))
				err = uploadFrom(files.session, local, remote, 0o600, nil)
				if err == nil {
					a.update(func() {
						if a.tab(t.id) == t && t.term == term && !t.closed.Peek() {
							term.Paste(shellQuotePath(remote, ""))
						}
					})
				}
			}
			if err != nil {
				a.update(func() { a.report(fmt.Errorf("upload pasted image: %w", err)) })
			}
		}(dir)
	})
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

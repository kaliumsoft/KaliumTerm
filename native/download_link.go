package native

import (
	"errors"
	"io/fs"
	"net/url"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"github.com/egoist/mygo"
	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"

	"kaliumterm/i18n"
)

// A Ctrl+click on a file path or file: link an SSH session printed offers to
// download it.

var (
	// linkPlace is the place in a file a printed path ends with.
	linkPlace = regexp.MustCompile(`:\d+(?::\d+)?$`)
	// linkScheme starts a URL, and a Windows drive.
	linkScheme = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9+.-]*:`)
	// drivePath is the path of a file: URL of a Windows drive.
	drivePath = regexp.MustCompile(`^/[A-Za-z][:|]`)
)

// remotePath reports whether a link the terminal would not open can be a
// file on the host: not a URL, a Windows path or a UNC path.
func bareRemoteName(link string) bool {
	name := linkPlace.ReplaceAllString(link, "")
	return name != "" && !strings.ContainsAny(name, "/\\") && !strings.Contains(name, ".")
}

func remotePath(link string) bool {
	name := linkPlace.ReplaceAllString(link, "")
	return name != "" && !linkScheme.MatchString(name) &&
		!strings.HasPrefix(name, "//") && !strings.ContainsAny(name, "\\\x00\r\n")
}

// linkedFile is the path on the host that a link names, and for a file: URL
// the host it names. It never reads that host: the file is the session's
// server's. ok is false for other URLs, Windows paths and UNC paths.
func linkedFile(link string) (name, host string, ok bool) {
	if len(link) < 5 || !strings.EqualFold(link[:5], "file:") {
		return link, "", remotePath(link)
	}
	u, err := url.Parse(link)
	if err != nil || !path.IsAbs(u.Path) || strings.HasPrefix(u.Path, "//") ||
		strings.HasSuffix(u.Host, ":") || drivePath.MatchString(u.Path) || strings.ContainsAny(u.Path, "\x00\r\n") {
		return "", "", false
	}
	return u.Path, u.Host, true
}

// plainText shows text from a remote program on one line, with control and
// bidirectional characters escaped and a very long one cut in the middle.
func plainText(text string) string {
	var runes []rune
	for _, r := range text {
		if unicode.IsGraphic(r) {
			runes = append(runes, r) // a backslash stays one, as in Windows paths
			continue
		}
		quoted := strconv.QuoteRuneToGraphic(r)
		runes = append(runes, []rune(quoted[1:len(quoted)-1])...)
	}
	if len(runes) > 400 {
		return string(runes[:150]) + " … " + string(runes[len(runes)-250:])
	}
	return string(runes)
}

// textLine is a line of a dialog's message. A path breaks anywhere, without
// hyphens that would look part of it; a sentence wraps at spaces.
type textLine struct {
	text string
	path bool
}

func messageLines(lines []textLine) {
	ui.Column().Style(s.Gap(4)).Children(func() {
		for _, line := range lines {
			ui.Text(line.text).Style(s.BreakAll(line.path))
		}
	})
}

// defaultDownloadFolder is the system's Downloads folder, wherever the user
// put it, if it is there, else the home folder.
func defaultDownloadFolder() (string, error) {
	if folder, err := mygo.App.Path(mygo.PathDownloads); err == nil && isFolder(folder) {
		return folder, nil
	}
	return os.UserHomeDir()
}

func isFolder(name string) bool {
	info, err := os.Stat(name)
	return err == nil && info.IsDir()
}

// downloadFolder is the first of the chosen folders that is there, else the
// default one; missing reports one passed over, as on an unplugged drive.
func downloadFolder(chosen ...string) (folder string, missing bool, err error) {
	for _, saved := range chosen {
		if saved == "" {
			continue
		}
		if isFolder(saved) {
			return saved, missing, nil
		}
		missing = true
	}
	folder, err = defaultDownloadFolder()
	return folder, missing, err
}

func pickFolder(parent *mygo.Window, from string) ([]string, error) {
	return mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: parent, Title: i18n.T("Download folder"),
		DefaultPath: from, Directory: true, CreateDirectories: true})
}

// chooseFolder asks for a folder and gives it to done on the main thread.
// Nothing happens while a picker is open, or when it is canceled.
func (a *nativeApp) chooseFolder(parent *mygo.Window, from string, done func(string)) {
	if a.picking {
		return
	}
	a.picking = true
	pick := a.pickFolder
	go func() {
		paths, err := pick(parent, from)
		a.update(func() {
			a.picking = false
			if err != nil {
				a.report(err)
			} else if len(paths) > 0 {
				done(paths[0])
			}
		})
	}()
}

// offerDownload asks whether to download the file t's session printed as
// link; cwd is the directory its shell reported, or "". Nothing is sent to
// the host before the user accepts.
func (a *nativeApp) offerDownload(t *tab, link, cwd string) {
	name, host, ok := linkedFile(link)
	if !ok {
		return
	}
	target, ok := a.sessionFiles(t)
	if !ok {
		a.notice.Set(i18n.T("Only files in an SSH session can be downloaded."))
		return
	}
	if _, connected := t.s.loggedIn(); !connected {
		a.notice.Set(i18n.T("Connect the session to download files."))
		return
	}
	saved, _ := a.savedHost(t.s.reconnect.HostID)
	// The session's, the host's, then the global setting: never a session's own settings.
	folder, missing, err := downloadFolder(t.downloadFolder, saved.DownloadFolder, a.data.Get().Settings.DownloadFolder)
	if err != nil {
		a.report(err)
		return
	}
	title := t.title.Peek()
	lines := []textLine{{plainText(name), true}, {text: i18n.T("From %s", plainText(title))}}
	if host != "" && !strings.EqualFold(host, "localhost") {
		lines = append(lines, textLine{text: i18n.T("The link names the host %s; the file comes from this session's server.", plainText(host))})
	}
	// show asks, or asks again with another folder, for this download only.
	var show func(folder string, missing, picked bool)
	show = func(folder string, missing, picked bool) {
		asked := append(slices.Clip(lines), textLine{text: i18n.T("To this computer:")}, textLine{plainText(folder), true})
		if missing {
			asked = append(asked, textLine{text: i18n.T("A download folder chosen before is not there, so this one is used.")})
		}
		r := &confirmRequest{title: i18n.T("Download this file?"), lines: asked, ok: i18n.T("Download"), extra: i18n.T("Change folder…")}
		r.onExtra = func() {
			a.chooseFolder(a.win, folder, func(chosen string) {
				// Not after the question was answered, or the session ended.
				if _, connected := t.s.loggedIn(); connected && a.confirming.Peek() == r {
					show(chosen, false, true)
				}
			})
		}
		r.onOK = func() {
			if t.s.prepared.nativeSSH != nil {
				target.SessionID = t.info.ID
			}
			a.rememberFolder(t, folder, picked)
			a.startDownload(target, title, name, cwd, folder)
		}
		a.ask(r)
	}
	show(folder, missing, false)
}

// whenListed runs fn once the host's side has listed, so that logging in and
// accepting its key are done as for any SFTP window.
func (v *filesWindow) whenListed(fn func()) {
	if v.right.dir != "" {
		fn()
		return
	}
	if v.hostKey.Peek() != nil || v.prompt.Peek() != nil {
		if v.right.status.Peek() != i18n.T("Loading…") { // asking how to retry
			v.held = append(v.held, fn)
			return
		}
	}
	v.held = nil // given up
	v.pending = append(v.pending, fn)
	if v.c != nil && v.right.status.Peek() != i18n.T("Loading…") {
		v.right.browse("", "") // it failed before: try again
	}
}

// download copies the file printed as name into the local folder to, or
// shows it if it is a folder.
func (v *filesWindow) download(name, cwd, to string) {
	session, shown := v.session, v.right.generation
	go func() {
		full, entry, err := findRemote(session, name, cwd)
		v.post(func() {
			switch {
			case err != nil:
				lines := []textLine{{plainText(name), true}, {text: plainText(err.Error())}}
				if errors.Is(err, errNoRemoteFile) {
					lines = append(lines, textLine{plainText(full), true})
				}
				v.ask(&filePrompt{title: i18n.T("Cannot download"), lines: lines})
			case entry.IsDir:
				if v.right.generation == shown { // else the user browsed on
					v.right.browse(full, "")
				}
			default:
				dir := session.parent(full)
				if v.right.generation == shown {
					v.right.browse(dir, entry.Name)
				}
				v.start(&transferJob{kind: transferCopy, from: session, to: localFiles{}, fromDir: dir, toDir: to,
					items: []sftpEntry{entry}, conflict: v.conflict})
			}
		})
	}()
}

var errNoRemoteFile = i18n.Error("No such file or folder on the host:")

// findRemote finds a printed path on the host, first as printed and then
// without a :line or :line:col. A relative one is in cwd if the host has
// that folder (the shell may have been on another host), else in the home
// folder. The entry follows symbolic links and keeps the printed name.
func findRemote(f *fileSession, name, cwd string) (full string, entry sftpEntry, err error) {
	names := []string{name}
	if short := linkPlace.ReplaceAllString(name, ""); short != name {
		names = append(names, short)
	}
	err = f.run(".", func(c remoteClient) error {
		home, err := c.RealPath(".")
		if err != nil {
			return err
		}
		base := home
		if path.IsAbs(cwd) && validRemotePath(cwd) {
			if e, err := c.Stat(cwd); err == nil && e.IsDir {
				base = cwd
			}
		}
		for _, name := range names {
			if rest, ok := strings.CutPrefix(name, "~/"); ok {
				full = path.Join(home, rest)
			} else if path.IsAbs(name) {
				full = path.Clean(name)
			} else {
				full = path.Join(base, name)
			}
			if !validRemotePath(full) {
				return errors.New(i18n.T("Invalid remote path"))
			}
			if entry, err = c.Stat(full); !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		return errNoRemoteFile
	})
	return full, entry, err
}

package native

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/egoist/mygo"

	"kaliumterm/i18n"
	"kaliumterm/storage"
)

var stableTag = regexp.MustCompile(`^v?(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$`)

func newerRelease(tag, current string) bool {
	next, old := stableTag.FindStringSubmatch(tag), stableTag.FindStringSubmatch(current)
	if next == nil || old == nil {
		return false
	}
	for i := 1; i <= 3; i++ {
		if len(next[i]) != len(old[i]) {
			return len(next[i]) > len(old[i])
		}
		if next[i] != old[i] {
			return next[i] > old[i]
		}
	}
	return false
}

func updateAsset(platform, arch, exe, home string) (name, kind string) {
	base := "kaliumterm-" + platform + "-" + arch
	dir := filepath.Dir(exe)
	switch platform {
	case "darwin":
		base = "kaliumterm-macos-" + arch
		if strings.HasSuffix(filepath.ToSlash(dir), ".app/Contents/MacOS") {
			return base + ".dmg", i18n.K("disk image")
		}
	case "windows":
		if _, err := os.Stat(filepath.Join(dir, "Uninstall.exe")); err == nil && strings.EqualFold(filepath.Base(exe), "kaliumterm.exe") {
			if _, err := os.Stat(filepath.Join(dir, "KaliumTerm-LICENSE.txt")); err == nil {
				return base + "-setup.exe", i18n.K("Windows installer")
			}
		}
		base += ".exe"
	case "linux":
		for _, prefix := range []string{"/usr/local", filepath.Join(home, ".local")} {
			if exe == filepath.Join(prefix, "bin", "kaliumterm") {
				if _, err := os.Stat(filepath.Join(prefix, "share/doc/kaliumterm/KaliumTerm-LICENSE.txt")); err == nil {
					if prefix == "/usr/local" {
						return base + "-install.sh", i18n.K("system installer")
					}
					return base + "-install.sh", i18n.K("user installer")
				}
			}
		}
	}
	return base, i18n.K("standalone binary")
}

type releaseAsset struct {
	Name, Digest string
	Size         int64
}
type githubRelease struct {
	Tag               string `json:"tag_name"`
	Draft, Prerelease bool
	Assets            []releaseAsset
}

var (
	releaseAPI   = "https://api.github.com/repos/kaliumsoft/KaliumTerm/releases/latest"
	downloadBase = "https://github.com/kaliumsoft/KaliumTerm/releases/download/"
	// updateClient is replaced in tests.
	updateClient = http.DefaultClient

	errUpToDate = errors.New("up to date")
	errNoAsset  = errors.New("no verified download for this build")

	// checking is set while an update check or install runs, so that the
	// startup check and the About button do not overlap.
	checking atomic.Bool
)

func getUpdate(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := updateClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Scheme != "https" {
		resp.Body.Close()
		return nil, fmt.Errorf(i18n.T("update request failed (%s)"), resp.Status)
	}
	return resp.Body, nil
}

// findUpdate returns the latest release and its asset called name when it is
// newer than this build. errUpToDate means it is not; errNoAsset means it is
// but has no download with a SHA-256 digest for this build.
func findUpdate(ctx context.Context, name string) (githubRelease, releaseAsset, error) {
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, err := getUpdate(lookup, releaseAPI)
	if err != nil {
		return githubRelease{}, releaseAsset{}, err
	}
	var release githubRelease
	err = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&release)
	body.Close()
	if err != nil {
		return githubRelease{}, releaseAsset{}, fmt.Errorf(i18n.T("read the update information: %w"), err)
	}
	if release.Draft || release.Prerelease || !newerRelease(release.Tag, appVersion) {
		return release, releaseAsset{}, errUpToDate
	}
	for _, asset := range release.Assets {
		if asset.Name == name && asset.Size > 0 && asset.Size <= 512<<20 && strings.HasPrefix(asset.Digest, "sha256:") {
			return release, asset, nil
		}
	}
	return release, releaseAsset{}, errNoAsset
}

// checkUpdate looks for a newer release and offers it. manual (the About
// button) also reports "up to date" and failures and ignores a skipped
// version; the startup check stays silent.
func checkUpdate(ctx context.Context, win *mygo.Window, store *storage.Store, manual bool) {
	if !checking.CompareAndSwap(false, true) {
		return
	}
	defer checking.Store(false)
	say := func(msg string) {
		if manual {
			mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: i18n.T("KaliumTerm update"), Message: msg})
		}
	}
	if !stableTag.MatchString(appVersion) {
		say(i18n.T("Update checks need a release build (this is %s).", appVersion))
		return
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		say(i18n.T("Could not locate the KaliumTerm executable: %s", err.Error()))
		return
	}
	home, _ := os.UserHomeDir()
	name, kind := updateAsset(runtime.GOOS, runtime.GOARCH, exe, home)
	release, asset, err := findUpdate(ctx, name)
	switch {
	case errors.Is(err, errUpToDate):
		say(i18n.T("KaliumTerm %s is up to date.", appVersion))
		return
	case errors.Is(err, errNoAsset):
		say(i18n.T("KaliumTerm %s is available, but has no verified download for this build.", release.Tag))
		return
	case err != nil:
		say(i18n.T("Could not check for updates: %s", err.Error()))
		return
	}
	if !manual && store != nil && store.Snapshot().Settings.SkippedUpdate == release.Tag {
		return
	}
	detail := i18n.T("Download and run the %s?", i18n.T(kind))
	switch kind {
	case "standalone binary":
		detail = i18n.T("Replace %s? Restart KaliumTerm when ready to use the update.", exe)
	case "disk image":
		detail = i18n.T("Download and open the disk image? Quit KaliumTerm before dragging the app to Applications.")
	case "Windows installer":
		detail = i18n.T("Download and launch setup? Close KaliumTerm before continuing in setup.")
	}
	answer, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: i18n.T("KaliumTerm update"), Message: i18n.T("KaliumTerm %s is available (current %s).", release.Tag, appVersion), Detail: detail, Buttons: []string{i18n.T("Later"), i18n.T("Skip this version"), i18n.T("Update")}})
	if err != nil {
		return
	}
	switch answer.Button {
	case 1:
		if store != nil {
			if err := store.Update(func(d *storage.Data) error { d.Settings.SkippedUpdate = release.Tag; return nil }); err != nil {
				log.Print(err)
			}
		}
		return
	case 2:
	default:
		return
	}
	msg, err := installUpdate(ctx, release.Tag, asset, exe, kind)
	if err != nil {
		mygo.Dialog.Error(i18n.T("KaliumTerm update failed"), err.Error())
	} else if msg != "" {
		mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: i18n.T("KaliumTerm update"), Message: msg})
	}
}

// removeStaleUpdates deletes the old executables that Windows updates leave
// beside the new one: a running program can be renamed but not deleted. It
// also deletes installers a day old, as the Windows one ends the program
// before it can.
func removeStaleUpdates() {
	dirs, _ := filepath.Glob(filepath.Join(os.TempDir(), "kaliumterm-update-*"))
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "kyroterm-update-*")) // from before the rename
	for _, dir := range append(dirs, old...) {
		if info, err := os.Lstat(dir); err == nil && info.IsDir() && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.RemoveAll(dir)
		}
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	dir := filepath.Dir(exe)
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		// KyroTerm's updater leaves its own behind, under the former name.
		if (strings.HasPrefix(e.Name(), ".kaliumterm-") || strings.HasPrefix(e.Name(), ".kyroterm-")) && strings.HasSuffix(e.Name(), ".previous") {
			_ = os.Remove(filepath.Join(dir, e.Name()))
		}
	}
}

func stageUpdate(dir string, src io.Reader, asset releaseAsset) (string, error) {
	file, err := os.CreateTemp(dir, ".kaliumterm-*"+filepath.Ext(asset.Name))
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(src, asset.Size+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && (n != asset.Size || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != asset.Digest) {
		err = fmt.Errorf(i18n.T("download verification failed for %s"), asset.Name)
	}
	if err == nil {
		err = os.Chmod(file.Name(), 0755)
	}
	if err != nil {
		os.Remove(file.Name())
		return "", err
	}
	return file.Name(), nil
}

// rootInstall runs the installer $1 from a copy that only root can change,
// once the copy has the SHA-256 $2: the user's programs could replace the
// download while the password is asked for.
const rootInstall = `set -eu
copy=$(mktemp)
trap 'rm -f -- "$copy"' EXIT
cat -- "$1" > "$copy"
printf '%s  %s\n' "$2" "$copy" | sha256sum -c - >/dev/null
/bin/sh "$copy"`

func installUpdate(ctx context.Context, tag string, asset releaseAsset, exe, kind string) (string, error) {
	dir := filepath.Dir(exe)
	if kind != "standalone binary" {
		var err error
		dir, err = os.MkdirTemp("", "kaliumterm-update-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
	}
	download, cancel := context.WithTimeout(ctx, 30*time.Minute) // for slow connections
	defer cancel()
	body, err := getUpdate(download, downloadBase+tag+"/"+asset.Name)
	if err != nil {
		return "", err
	}
	path, err := stageUpdate(dir, body, asset)
	body.Close()
	if err != nil {
		return "", err
	}
	defer os.Remove(path)
	var cmd *exec.Cmd
	switch kind {
	case "disk image":
		cmd = exec.Command("/usr/bin/hdiutil", "attach", "-autoopen", path)
	case "Windows installer":
		return "", exec.Command(path).Run()
	case "user installer":
		cmd = exec.Command("/bin/sh", path, "--user")
	case "system installer":
		cmd = exec.Command("pkexec", "/bin/sh", "-c", rootInstall, "sh", path, strings.TrimPrefix(asset.Digest, "sha256:"))
	default:
		if runtime.GOOS == "windows" {
			// Windows locks running executables against replacement but allows renaming.
			old := path + ".previous"
			if err := os.Rename(exe, old); err != nil {
				return "", err
			}
			if err := os.Rename(path, exe); err != nil {
				if restore := os.Rename(old, exe); restore != nil {
					return "", fmt.Errorf(i18n.T("%w (restore failed: %v)"), err, restore)
				}
				return "", err
			}
		} else if err := os.Rename(path, exe); err != nil {
			return "", err
		}
	}
	if cmd != nil {
		if out, err := cmd.CombinedOutput(); err != nil {
			return "", fmt.Errorf("%w\n%s", err, out)
		}
		if kind == "disk image" {
			return "", nil
		}
	}
	return i18n.T("KaliumTerm %s installed. Restart when ready.", tag), nil
}

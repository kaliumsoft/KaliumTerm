package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo"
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
	base := "kyroterm-" + platform + "-" + arch
	dir := filepath.Dir(exe)
	switch platform {
	case "darwin":
		base = "kyroterm-macos-" + arch
		if strings.HasSuffix(filepath.ToSlash(dir), ".app/Contents/MacOS") {
			return base + ".dmg", "disk image"
		}
	case "windows":
		if _, err := os.Stat(filepath.Join(dir, "Uninstall.exe")); err == nil && strings.EqualFold(filepath.Base(exe), "kyroterm.exe") {
			if _, err := os.Stat(filepath.Join(dir, "KyroTerm-LICENSE.txt")); err == nil {
				return base + "-setup.exe", "Windows installer"
			}
		}
		base += ".exe"
	case "linux":
		for _, prefix := range []string{"/usr/local", filepath.Join(home, ".local")} {
			if exe == filepath.Join(prefix, "bin", "kyroterm") {
				if _, err := os.Stat(filepath.Join(prefix, "share/doc/kyroterm/KyroTerm-LICENSE.txt")); err == nil {
					if prefix == "/usr/local" {
						return base + "-install.sh", "system installer"
					}
					return base + "-install.sh", "user installer"
				}
			}
		}
	}
	return base, "standalone binary"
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

func getUpdate(ctx context.Context, url string) (io.ReadCloser, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || resp.Request.URL.Scheme != "https" {
		resp.Body.Close()
		return nil, fmt.Errorf("update request failed (%s)", resp.Status)
	}
	return resp.Body, nil
}

// checkUpdate looks for a newer release. manual (the About button) also
// reports "up to date" and failures; the startup check stays silent.
func checkUpdate(ctx context.Context, win *mygo.Window, manual bool) {
	say := func(msg string) {
		if manual {
			mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: "KyroTerm update", Message: msg})
		}
	}
	if !stableTag.MatchString(appVersion) {
		say("Update checks need a release build (this is " + appVersion + ").")
		return
	}
	exe, err := os.Executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		say("Could not locate the KyroTerm executable: " + err.Error())
		return
	}
	home, _ := os.UserHomeDir()
	name, kind := updateAsset(runtime.GOOS, runtime.GOARCH, exe, home)
	lookup, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	body, err := getUpdate(lookup, "https://api.github.com/repos/mbartsch/KyroTerm/releases/latest")
	if err != nil {
		say("Could not check for updates: " + err.Error())
		return
	}
	var release githubRelease
	err = json.NewDecoder(io.LimitReader(body, 1<<20)).Decode(&release)
	body.Close()
	if err != nil {
		say("Could not read the update information: " + err.Error())
		return
	}
	if release.Draft || release.Prerelease || !newerRelease(release.Tag, appVersion) {
		say("KyroTerm " + appVersion + " is up to date.")
		return
	}
	for _, asset := range release.Assets {
		if asset.Name != name || asset.Size <= 0 || asset.Size > 512<<20 || !strings.HasPrefix(asset.Digest, "sha256:") {
			continue
		}
		detail := "Download and run the " + kind + "?"
		switch kind {
		case "standalone binary":
			detail = "Replace " + exe + "? Restart KyroTerm when ready to use the update."
		case "disk image":
			detail = "Download and open the disk image? Quit KyroTerm before dragging the app to Applications."
		case "Windows installer":
			detail = "Download and launch setup? Close KyroTerm before continuing in setup."
		}
		answer, err := mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: "KyroTerm update", Message: "KyroTerm " + release.Tag + " is available (current " + appVersion + ").", Detail: detail, Buttons: []string{"Cancel", "Update"}})
		if err != nil || answer.Button != 1 {
			return
		}
		msg, err := installUpdate(ctx, release.Tag, asset, exe, kind)
		if err != nil {
			mygo.Dialog.Error("KyroTerm update failed", err.Error())
		} else if msg != "" {
			mygo.Dialog.Message(mygo.MessageOptions{Parent: win, Title: "KyroTerm update", Message: msg})
		}
		return
	}
	say("KyroTerm " + release.Tag + " is available, but has no verified download for this build.")
}

func stageUpdate(dir string, src io.Reader, asset releaseAsset) (string, error) {
	file, err := os.CreateTemp(dir, ".kyroterm-*"+filepath.Ext(asset.Name))
	if err != nil {
		return "", err
	}
	hash := sha256.New()
	n, err := io.Copy(io.MultiWriter(file, hash), io.LimitReader(src, asset.Size+1))
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err == nil && (n != asset.Size || fmt.Sprintf("sha256:%x", hash.Sum(nil)) != asset.Digest) {
		err = fmt.Errorf("download verification failed for %s", asset.Name)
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

func installUpdate(ctx context.Context, tag string, asset releaseAsset, exe, kind string) (string, error) {
	dir := filepath.Dir(exe)
	if kind != "standalone binary" {
		var err error
		dir, err = os.MkdirTemp("", "kyroterm-update-")
		if err != nil {
			return "", err
		}
		defer os.RemoveAll(dir)
	}
	download, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	body, err := getUpdate(download, "https://github.com/mbartsch/KyroTerm/releases/download/"+tag+"/"+asset.Name)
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
		cmd = exec.Command("pkexec", "/bin/sh", path)
	default:
		if runtime.GOOS == "windows" {
			// Windows locks running executables against replacement but allows renaming.
			old := path + ".previous"
			if err := os.Rename(exe, old); err != nil {
				return "", err
			}
			if err := os.Rename(path, exe); err != nil {
				if restore := os.Rename(old, exe); restore != nil {
					return "", fmt.Errorf("%w (restore failed: %v)", err, restore)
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
	return "KyroTerm " + tag + " installed. Restart when ready.", nil
}

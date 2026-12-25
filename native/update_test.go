package native

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestNewerRelease(t *testing.T) {
	for tag, want := range map[string]bool{"v0.1.10": true, "1.0.0": true, "0.1.9": false, "0.1.8": false, "0.2.0-beta": false, "../1.0.0": false} {
		if newerRelease(tag, "v0.1.9") != want {
			t.Error(tag)
		}
	}
	if newerRelease("1.0.0", "dev") {
		t.Error("development build offered update")
	}
}

func TestUpdateAsset(t *testing.T) {
	home := t.TempDir()
	prefix := filepath.Join(home, ".local")
	linux := filepath.Join(prefix, "bin", "kaliumterm")
	windows := filepath.Join(home, "kaliumterm.exe")
	check := func(platform, arch, path, want string) {
		t.Helper()
		if got, _ := updateAsset(platform, arch, path, home); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	check("linux", "amd64", linux, "kaliumterm-linux-amd64")
	// A standalone binary keeps its former file name through an update.
	check("linux", "amd64", filepath.Join(home, "kyroterm"), "kaliumterm-linux-amd64")
	check("windows", "amd64", filepath.Join(home, "kyroterm.exe"), "kaliumterm-windows-amd64.exe")
	check("windows", "amd64", windows, "kaliumterm-windows-amd64.exe")
	for _, file := range []string{filepath.Join(prefix, "share/doc/kaliumterm/KaliumTerm-LICENSE.txt"), filepath.Join(home, "Uninstall.exe"), filepath.Join(home, "KaliumTerm-LICENSE.txt")} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check("linux", "amd64", linux, "kaliumterm-linux-amd64-install.sh")
	check("windows", "amd64", windows, "kaliumterm-windows-amd64-setup.exe")
	check("darwin", "arm64", "/Applications/KaliumTerm.app/Contents/MacOS/kaliumterm", "kaliumterm-macos-arm64.dmg")
	check("darwin", "amd64", "/tmp/kaliumterm", "kaliumterm-macos-amd64")
}

func TestStageUpdate(t *testing.T) {
	dir := t.TempDir()
	asset := releaseAsset{Name: "test.exe", Size: 3, Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte("abc")))}
	for _, bad := range []string{"ab", "abd", "abcd"} {
		if _, err := stageUpdate(dir, strings.NewReader(bad), asset); err == nil {
			t.Fatal(bad)
		}
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatal(files, err)
	}
	path, err := stageUpdate(dir, strings.NewReader("abc"), asset)
	if err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(path); err != nil || string(data) != "abc" {
		t.Fatal(data, err)
	}
}

// updateServer serves a fake release list and downloads over TLS, and points
// the updater at it.
func updateServer(t *testing.T, tag, asset string, content []byte, digest string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/latest", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"tag_name":%q,"assets":[{"name":%q,"size":%d,"digest":%q}]}`, tag, asset, len(content), digest)
	})
	mux.HandleFunc("/download/", func(w http.ResponseWriter, r *http.Request) { w.Write(content) })
	server := httptest.NewTLSServer(mux)
	t.Cleanup(server.Close)
	oldClient, oldAPI, oldBase, oldVersion := updateClient, releaseAPI, downloadBase, appVersion
	t.Cleanup(func() { updateClient, releaseAPI, downloadBase, appVersion = oldClient, oldAPI, oldBase, oldVersion })
	updateClient, releaseAPI, downloadBase, appVersion = server.Client(), server.URL+"/latest", server.URL+"/download/", "0.0.1"
}

func TestFindUpdate(t *testing.T) {
	content := []byte("new binary")
	digest := fmt.Sprintf("sha256:%x", sha256.Sum256(content))
	updateServer(t, "0.0.2", "kaliumterm-test", content, digest)
	release, asset, err := findUpdate(context.Background(), "kaliumterm-test")
	if err != nil || release.Tag != "0.0.2" || asset.Digest != digest {
		t.Fatalf("newer release: %+v %+v %v", release, asset, err)
	}
	if _, _, err := findUpdate(context.Background(), "kaliumterm-other"); !errors.Is(err, errNoAsset) {
		t.Fatalf("asset for another build: %v", err)
	}
	appVersion = "0.0.2"
	if _, _, err := findUpdate(context.Background(), "kaliumterm-test"); !errors.Is(err, errUpToDate) {
		t.Fatalf("same version: %v", err)
	}
	updateServer(t, "0.0.2", "kaliumterm-test", content, "")
	if _, _, err := findUpdate(context.Background(), "kaliumterm-test"); !errors.Is(err, errNoAsset) {
		t.Fatalf("asset without a digest: %v", err)
	}
}

func TestInstallUpdateReplacesStandaloneBinary(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows renames the running executable instead")
	}
	content := []byte("new binary")
	good := fmt.Sprintf("sha256:%x", sha256.Sum256(content))
	exe := filepath.Join(t.TempDir(), "kaliumterm")
	if err := os.WriteFile(exe, []byte("old binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	// A download that does not match its digest leaves the executable alone.
	updateServer(t, "0.0.2", "kaliumterm-test", content, good)
	bad := releaseAsset{Name: "kaliumterm-test", Size: int64(len(content)), Digest: "sha256:" + strings.Repeat("0", 64)}
	if _, err := installUpdate(context.Background(), "0.0.2", bad, exe, "standalone binary"); err == nil {
		t.Fatal("installed a download with the wrong digest")
	}
	if got, _ := os.ReadFile(exe); string(got) != "old binary" {
		t.Fatalf("executable changed to %q", got)
	}
	if left, _ := filepath.Glob(filepath.Join(filepath.Dir(exe), ".kaliumterm-*")); len(left) != 0 {
		t.Fatalf("staged files left behind: %v", left)
	}
	asset := releaseAsset{Name: "kaliumterm-test", Size: int64(len(content)), Digest: good}
	if _, err := installUpdate(context.Background(), "0.0.2", asset, exe, "standalone binary"); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(exe); string(got) != "new binary" {
		t.Fatalf("executable is %q", got)
	}
}

func TestRemoveStaleUpdates(t *testing.T) {
	dir := filepath.Dir(mustExecutable(t))
	for _, name := range []string{".kaliumterm-test123.exe.previous", ".kyroterm-test123.exe.previous"} {
		stale := filepath.Join(dir, name)
		if err := os.WriteFile(stale, nil, 0o644); err != nil {
			t.Skip("test executable folder is not writable")
		}
		t.Cleanup(func() { os.Remove(stale) })
		removeStaleUpdates()
		if _, err := os.Stat(stale); !os.IsNotExist(err) {
			t.Fatal("stale update file kept: " + name)
		}
	}
}

func mustExecutable(t *testing.T) string {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	return exe
}

func TestSystemInstallerRunsOnlyTheCheckedFile(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the system installer is for Linux")
	}
	dir := t.TempDir()
	ran := filepath.Join(dir, "ran")
	content := []byte("#!/bin/sh\necho good > '" + ran + "'\n")
	asset := releaseAsset{Name: "kaliumterm-test", Size: int64(len(content)), Digest: fmt.Sprintf("sha256:%x", sha256.Sum256(content))}
	updateServer(t, "0.0.2", asset.Name, content, asset.Digest)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("RAN", ran)
	for _, tc := range []struct{ name, tamper, want string }{
		{"unchanged", "", "good\n"},
		// Replaces every argument that is a file outside /bin, as another program could.
		{"replaced", `for f; do case $f in /bin/*) ;; /*) echo 'echo bad > "$RAN"' > "$f" ;; esac; done` + "\n", ""},
	} {
		_ = os.Remove(ran)
		if err := os.WriteFile(filepath.Join(dir, "pkexec"), []byte("#!/bin/sh\n"+tc.tamper+"exec \"$@\"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		_, err := installUpdate(context.Background(), "0.0.2", asset, filepath.Join(dir, "kaliumterm"), "system installer")
		if got, _ := os.ReadFile(ran); string(got) != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s: ran %q, error %v", tc.name, got, err)
		}
	}
}

func TestRemoveStaleInstallers(t *testing.T) {
	temp := t.TempDir()
	t.Setenv("TMPDIR", temp)
	t.Setenv("TMP", temp)
	old, recent := filepath.Join(temp, "kaliumterm-update-1"), filepath.Join(temp, "kaliumterm-update-2")
	former := filepath.Join(temp, "kyroterm-update-3")
	for _, dir := range []string{old, recent, former} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "setup.exe"), nil, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	yesterday := time.Now().Add(-25 * time.Hour)
	if err := os.Chtimes(old, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(former, yesterday, yesterday); err != nil {
		t.Fatal(err)
	}
	removeStaleUpdates()
	if _, err := os.Stat(former); !os.IsNotExist(err) {
		t.Error("installer under the former name kept")
	}
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Error("old installer kept")
	}
	if _, err := os.Stat(recent); err != nil {
		t.Error("removed an installer that may be running")
	}
}

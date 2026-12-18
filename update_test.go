package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
	linux := filepath.Join(prefix, "bin", "kyroterm")
	windows := filepath.Join(home, "kyroterm.exe")
	check := func(platform, arch, path, want string) {
		t.Helper()
		if got, _ := updateAsset(platform, arch, path, home); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	check("linux", "amd64", linux, "kyroterm-linux-amd64")
	check("windows", "amd64", windows, "kyroterm-windows-amd64.exe")
	for _, file := range []string{filepath.Join(prefix, "share/doc/kyroterm/KyroTerm-LICENSE.txt"), filepath.Join(home, "Uninstall.exe"), filepath.Join(home, "KyroTerm-LICENSE.txt")} {
		if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	check("linux", "amd64", linux, "kyroterm-linux-amd64-install.sh")
	check("windows", "amd64", windows, "kyroterm-windows-amd64-setup.exe")
	check("darwin", "arm64", "/Applications/KyroTerm.app/Contents/MacOS/kyroterm", "kyroterm-macos-arm64.dmg")
	check("darwin", "amd64", "/tmp/kyroterm", "kyroterm-macos-amd64")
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

//go:build linux || darwin

package main

import (
	"context"
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestPTYDrainsOutputAfterExit(t *testing.T) {
	if runtime.GOOS == "darwin" {
		t.Skip("macOS revokes the controlling terminal when the session leader exits")
	}
	// The 400 ms idle timeout counts from the last output, not from the exit.
	assertPTYOutput(t, `(trap '' HUP; for i in 1 2 3 4 5 6 7 8 9 10; do echo line$i; sleep 0.1; done; echo done-draining) & sleep 0.05; exit 0`, "done-draining")
}

func TestPTYCapturesOutputAtExit(t *testing.T) {
	assertPTYOutput(t, `printf 'last line\n'; exit 0`, "last line\r\n")
}

func assertPTYOutput(t *testing.T, script, expected string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	capture := &ptyCapture{}
	_, wait, err := openPTYWithEnv(ctx, "/bin/sh", []string{"-c", script}, os.Environ(), "", capture)
	if err != nil {
		t.Fatal(err)
	}
	if err := wait(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(capture.String(), expected) {
		t.Fatalf("output was cut off: got %q, want %q", capture.String(), expected)
	}
}

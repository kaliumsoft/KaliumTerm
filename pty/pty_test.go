//go:build windows || linux || darwin

package pty

import (
	"bytes"
	"context"
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

type ptyCapture struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (capture *ptyCapture) Write(data []byte) (int, error) {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return capture.buffer.Write(data)
}

func (capture *ptyCapture) String() string {
	capture.mu.Lock()
	defer capture.mu.Unlock()
	return capture.buffer.String()
}

func TestPTYInteractiveShell(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	program, args, commands := "/bin/sh", []string{"-i"}, "stty size\rprintf '%s\\n' kaliumterm-$KALIUMTERM_PTY_SUFFIX\r"
	if runtime.GOOS == "windows" {
		program, args = "cmd.exe", []string{"/D", "/Q"}
		commands = "echo kaliumterm-%KALIUMTERM_PTY_SUFFIX%\r"
	}
	var output ptyCapture
	env := append(os.Environ(), "KALIUMTERM_PTY_SUFFIX=pty-output")
	input, wait, err := OpenWithEnv(ctx, program, args, env, t.TempDir(), &output)
	if errors.Is(err, ErrUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatal(err)
	}
	defer input.Close()
	if err := input.(interface{ Resize(rows, cols uint16) error }).Resize(31, 103); err != nil {
		t.Fatal(err)
	}
	if _, err := input.Write([]byte(commands)); err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for !strings.Contains(output.String(), "kaliumterm-pty-output") {
		select {
		case <-ctx.Done():
			t.Fatalf("expected command output, got %q", output.String())
		case <-ticker.C:
		}
	}
	if _, err := input.Write([]byte("exit\r")); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- wait() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("shell did not exit after sending commands")
	}
	if text := output.String(); runtime.GOOS != "windows" && !strings.Contains(text, "31 103") {
		t.Fatalf("expected resized terminal dimensions, got %q", text)
	}
}

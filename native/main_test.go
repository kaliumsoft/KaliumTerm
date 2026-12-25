package native

import (
	"os"
	"runtime"
	"strings"
	"testing"
)

// TestSessionOutputTrim checks that the output buffer keeps the newest
// output and its offset once it passes the limit.
func TestSessionOutputTrim(t *testing.T) {
	s := &session{}
	chunk := strings.Repeat("x", 4096)
	total := 0
	for total <= 3*outputLimit {
		s.Write([]byte(chunk))
		total += len(chunk)
	}
	s.Write([]byte("end"))
	total += 3
	if len(s.output) > 2*outputLimit || s.offset+int64(len(s.output)) != int64(total) || !strings.HasSuffix(string(s.output), "end") {
		t.Fatalf("len %d offset %d total %d", len(s.output), s.offset, total)
	}
}

func TestLocalShellIsTheUsers(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no SHELL")
	}
	for set, want := range map[string]string{"/bin/zsh": "/bin/zsh", "": "/bin/sh"} {
		t.Setenv("SHELL", set)
		if program, _, err := (sessionOptions{}).command(); err != nil || program != want {
			t.Errorf("SHELL %q: %q, %v", set, program, err)
		}
	}
}

func TestAdoptLegacyEnv(t *testing.T) {
	for _, name := range []string{"KYROTERM_DATA", "KYROTERM_JUMPS", "KALIUMTERM_DATA", "KALIUMTERM_JUMPS"} {
		t.Setenv(name, "") // restored after the test
		if err := os.Unsetenv(name); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("KYROTERM_DATA", "old")
	t.Setenv("KYROTERM_JUMPS", "[]")
	t.Setenv("KALIUMTERM_DATA", "new")
	adoptLegacyEnv()
	if data, jumps := os.Getenv("KALIUMTERM_DATA"), os.Getenv(jumpsEnv); data != "new" || jumps != "[]" {
		t.Errorf("data %q, jumps %q", data, jumps)
	}
	for _, name := range []string{"KYROTERM_DATA", "KYROTERM_JUMPS"} {
		if _, set := os.LookupEnv(name); set {
			t.Errorf("%s still set", name)
		}
	}
}

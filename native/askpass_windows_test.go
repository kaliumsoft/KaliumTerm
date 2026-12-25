package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestAskpassFromGUIExecutable checks that the executable built for the GUI
// subsystem, as released, still answers OpenSSH's askpass prompts on its
// redirected standard output.
func TestAskpassFromGUIExecutable(t *testing.T) {
	exe := filepath.Join(t.TempDir(), "kaliumterm-askpass.exe")
	build := exec.Command("go", "build", "-ldflags=-H=windowsgui", "-o", exe, "..")
	if output, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, output)
	}
	const known = "user@example.test's password:"
	env, err := serveAskpass(t.Context(), func(ask askpassRequest) (string, bool) { return "s3cret", ask.Prompt == known })
	if err != nil {
		t.Fatal(err)
	}
	ask := func(prompt string) (string, error) {
		cmd := exec.Command(exe, prompt)
		cmd.Env = append(os.Environ(), env...)
		output, err := cmd.Output()
		return strings.TrimSpace(string(output)), err
	}
	if answer, err := ask(known + " "); err != nil || answer != "s3cret" {
		t.Fatalf("askpass answered %q, %v", answer, err)
	}
	if answer, err := ask("other@example.test's password:"); err == nil || answer != "" {
		t.Fatalf("askpass answered another user's prompt: %q, %v", answer, err)
	}
}

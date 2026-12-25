package native

import (
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestCrashIsLogged(t *testing.T) {
	const env = "KALIUMTERM_TEST_CRASH"
	if dir := os.Getenv(env); dir != "" {
		if err := keepLog(dir); err != nil {
			t.Fatal(err)
		}
		log.Print("before the crash")
		go panic("test crash")
		select {}
	}
	dir := filepath.Join(t.TempDir(), "data")
	cmd := exec.Command(os.Args[0], "-test.run=^TestCrashIsLogged$")
	cmd.Env = append(os.Environ(), env+"="+dir)
	if err := cmd.Run(); err == nil {
		t.Fatal("the program did not crash")
	}
	raw, err := os.ReadFile(filepath.Join(dir, "kaliumterm.log"))
	if text := string(raw); err != nil || !strings.Contains(text, "before the crash") || !strings.Contains(text, "panic: test crash") {
		t.Fatalf("log %q, %v", text, err)
	}
}

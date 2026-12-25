package native

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kaliumterm/storage"
)

// Windows OpenSSH rejects keys whose ACL lets anyone but the owner, SYSTEM
// or Administrators read them, so saved keys must not inherit the folder ACL.
func TestWriteKeyIsAcceptedByWindowsOpenSSH(t *testing.T) {
	// Use the native client: Git for Windows' ssh-keygen does not check ACLs.
	keygen := filepath.Join(os.Getenv("SystemRoot"), "System32", "OpenSSH", "ssh-keygen.exe")
	if _, err := os.Stat(keygen); err != nil {
		t.Skip("Windows OpenSSH is unavailable")
	}
	dir := t.TempDir()
	if output, err := exec.Command("icacls", dir, "/grant", "*S-1-1-0:(OI)(CI)R").CombinedOutput(); err != nil {
		t.Fatalf("grant Everyone read: %v: %s", err, output)
	}
	store, err := storage.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	entry, private, err := generateKey("Ed25519", "test")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.WriteKey(entry.ID, private); err != nil {
		t.Fatal(err)
	}
	path, _ := store.KeyPath(entry.ID)
	output, err := exec.Command(keygen, "-y", "-f", path).CombinedOutput()
	if err != nil {
		t.Fatalf("OpenSSH rejected the saved key: %v: %s", err, output)
	}
	if !strings.HasPrefix(string(output), "ssh-ed25519 ") {
		t.Fatalf("unexpected public key: %s", output)
	}
}

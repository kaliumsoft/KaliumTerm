package native

import (
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestValidatePrivateKeyRejectsHeaderOnly(t *testing.T) {
	if _, err := validatePrivateKey([]byte("-----BEGIN OPENSSH PRIVATE KEY-----\nxx\n")); err == nil {
		t.Fatal("accepted a header-only key")
	}
}

func TestKeysForProblemNeedsFingerprintForChangedKey(t *testing.T) {
	keys := []scannedHostKey{{Fingerprint: "SHA256:a"}, {Fingerprint: "SHA256:b"}}
	if _, err := keysForProblem(hostKeyProblem{Changed: true}, keys); err == nil {
		t.Fatal("offered keys without a fingerprint to match")
	}
}

func TestTelnetPasswordPromptSplitAcrossReads(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := server.Read(buf)
		got <- string(buf[:n])
	}()
	c := &telnetConnection{output: io.Discard, secret: "pw", passwordPrompts: telnetPrompts("password"), conn: client}
	for _, part := range []string{"Pass", "word:"} {
		if err := c.receive([]byte(part)); err != nil {
			t.Fatal(err)
		}
	}
	if reply := <-got; reply != "pw\r\n" && reply != "pw\n" {
		t.Fatalf("reply %q", reply)
	}
}

func TestValidatePrivateKeyAcceptsEncryptedKey(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not installed")
	}
	path := filepath.Join(t.TempDir(), "key")
	if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", "secret", "-f", path).CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	pem, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := validatePrivateKey(pem); err != nil {
		t.Fatalf("rejected an encrypted key: %v", err)
	}
	if _, err := validatePrivateKey(pem[:len(pem)/2]); err == nil {
		t.Fatal("accepted a truncated encrypted key")
	}
}

func TestTelnetPasswordWaitsForItsPrompt(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	got := make(chan string, 1)
	go func() {
		buf := make([]byte, 64)
		n, _ := server.Read(buf)
		got <- string(buf[:n])
	}()
	c := &telnetConnection{output: io.Discard, secret: "pw", passwordPrompts: telnetPrompts("password"), conn: client}
	if err := c.receive([]byte("Forgot your password: call IT.\r\nlogin: ")); err != nil {
		t.Fatal(err)
	}
	if c.secret == "" {
		t.Fatal("answered the user name prompt with the password")
	}
	if err := c.receive([]byte("me\r\nPassword: ")); err != nil {
		t.Fatal(err)
	}
	if reply := <-got; reply != "pw\r\n" && reply != "pw\n" {
		t.Fatalf("reply %q", reply)
	}
}

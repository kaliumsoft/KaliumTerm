package putty

import (
	"bytes"
	"crypto/ed25519"
	"crypto/hmac"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kaliumterm/storage"
)

func TestPuttyImport(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(dir, "synthetic.ppk")
	key, _ := fixturePuttyEd25519("3")
	if err := os.WriteFile(keyPath, key, 0o600); err != nil {
		t.Fatal(err)
	}
	makeSession := func(name, config string) puttySession {
		return puttySession{name: decodePuttyName(name), values: parsePuttyFile(config)}
	}
	sessions := []puttySession{
		makeSession("My%20box", "HostName=me@10.0.0.5\r\nPortNumber=2200\nProtocol=ssh\nPublicKeyFile="+keyPath+
			"\nPortForwardings=L8080=localhost:80,D1080,4R0.0.0.0:9000=db:5432,6L[::1]:2201=[2001:db8::1]:22,L7777=D\n"),
		makeSession("Other%20box", "HostName=me@10.0.0.6\nPublicKeyFile="+keyPath),
		makeSession("old", "HostName=vax\nPortNumber=0\nProtocol=telnet\nLineCodePage=ISO-8859-1:1998 (Latin-1, West Europe)"),
		makeSession("Default%20Settings", "HostName=\nProtocol=ssh"),
		makeSession("raw", "HostName=x\nProtocol=raw"),
		makeSession("Serial", "SerialLine=COM10\nSerialSpeed=19200\nProtocol=serial"),
	}
	count, err := importPuttySessions(store, sessions)
	if err != nil || count != 3 {
		t.Fatalf("first import count=%d, err=%v", count, err)
	}
	count, err = importPuttySessions(store, sessions)
	if err != nil || count != 0 {
		t.Fatalf("repeat import count=%d, err=%v", count, err)
	}
	saved, err := storage.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	data := saved.Snapshot()
	if len(data.Hosts) != 3 || len(data.Rules) != 5 || len(data.Keys) != 1 {
		t.Fatalf("unexpected import totals: hosts=%d rules=%d keys=%d", len(data.Hosts), len(data.Rules), len(data.Keys))
	}
	host := data.Hosts[0]
	if host.Label != "My box" || host.Username != "me" || host.Address != "10.0.0.5" || host.Port != 2200 ||
		host.Protocol != storage.ProtocolSSH || host.Group != "PuTTY" || host.KeyID == nil || *host.KeyID != data.Keys[0].ID {
		t.Fatalf("SSH fields were not preserved")
	}
	if data.Hosts[1].KeyID == nil || *data.Hosts[1].KeyID != data.Keys[0].ID {
		t.Fatalf("duplicate key was not reused")
	}
	if host := data.Hosts[2]; host.Protocol != storage.ProtocolTelnet || host.Port != 23 || !host.Latin1 {
		t.Fatalf("Telnet fields were not preserved")
	}
	if data.Rules[2].BindAddress != "0.0.0.0" || data.Rules[2].Kind != "Remote" ||
		data.Rules[3].BindAddress != "::1" || data.Rules[3].DestHost != "2001:db8::1" ||
		data.Rules[4].Kind != "Dynamic" || data.Rules[4].HostID != host.ID {
		t.Fatalf("forwarding fields were not preserved")
	}
	if data.Settings.Serial.Path != "COM10" || data.Settings.Serial.Baud != 19200 {
		t.Fatalf("serial fields were not preserved")
	}
	// A later import keeps the serial port the user set.
	if _, err := importPuttySessions(saved, []puttySession{makeSession("Serial2", "SerialLine=COM3\nProtocol=serial")}); err != nil {
		t.Fatal(err)
	}
	if got := saved.Snapshot().Settings.Serial.Path; got != "COM10" {
		t.Fatalf("serial port replaced with %q", got)
	}
	for input, want := range map[string]string{"caf%C3%A9": "café", "caf%E9": "café", "%ZZ+%20": "%ZZ+ "} {
		if got := decodePuttyName(input); got != want {
			t.Errorf("decodePuttyName(%q) = %q, want %q", input, got, want)
		}
	}
}

func fixturePuttyEd25519(version string) ([]byte, string) {
	algorithm, comment := "ssh-ed25519", "synthetic-key"
	seed := bytes.Repeat([]byte{0xab}, ed25519.SeedSize)
	seed[1], seed[len(seed)-1] = 4, 17
	key := ed25519.NewKeyFromSeed(seed)
	public := AppendSSHString(nil, []byte(algorithm))
	public = AppendSSHString(public, key[ed25519.SeedSize:])
	private := AppendSSHString(nil, seed)
	mac := hmac.New(sha256.New, nil)
	if version == "2" {
		key := sha1.Sum([]byte("putty-private-key-file-mac-key"))
		mac = hmac.New(sha1.New, key[:])
	}
	for _, field := range [][]byte{[]byte(algorithm), []byte("none"), []byte(comment), public, private} {
		_, _ = mac.Write(AppendSSHString(nil, field))
	}
	publicText := base64.StdEncoding.EncodeToString(public)
	privateText := base64.StdEncoding.EncodeToString(private)
	return []byte(fmt.Sprintf("PuTTY-User-Key-File-%s: %s\nEncryption: none\nComment: %s\nPublic-Lines: 1\n%s\nPrivate-Lines: 1\n%s\nPrivate-MAC: %s\n",
			version, algorithm, comment, publicText, privateText, hex.EncodeToString(mac.Sum(nil)))),
		algorithm + " " + publicText
}

func TestPuttyKeyConversion(t *testing.T) {
	for _, version := range []string{"2", "3"} {
		t.Run(version, func(t *testing.T) {
			raw, expected := fixturePuttyEd25519(version)
			key, err := DecodeKey(raw)
			if err != nil || key.Public != expected || key.locked {
				t.Fatalf("key conversion failed: %v", err)
			}
			parsed, err := DecodeKey(key.private)
			if err != nil || parsed.Public != expected || parsed.locked {
				t.Fatalf("converted key could not be parsed: %v", err)
			}
			tampered := bytes.Replace(raw, []byte("synthetic-key"), []byte("changed"), 1)
			if _, err := DecodeKey(tampered); err == nil {
				t.Fatal("tampered PPK was accepted")
			}
			// An encrypted .ppk is refused, not saved as a key OpenSSH cannot read.
			locked := bytes.Replace(raw, []byte("Encryption: none"), []byte("Encryption: aes256-cbc"), 1)
			if _, err := DecodeKey(locked); err == nil {
				t.Fatal("encrypted PPK was accepted")
			}
		})
	}
}

func TestPuttyKeyAcceptedByOpenSSH(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("OpenSSH is unavailable")
	}
	const syntheticKeyFilename = "synthetic-key"
	raw, expected := fixturePuttyEd25519("3")
	key, err := DecodeKey(raw)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), syntheticKeyFilename)
	if err := os.WriteFile(path, key.private, 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := exec.Command(keygen, "-y", "-f", path).CombinedOutput()
	if err != nil && runtime.GOOS == "windows" && strings.Contains(string(output), "UNPROTECTED PRIVATE KEY FILE") {
		// Native Windows OpenSSH can inspect the public envelope without opening the private data.
		_, encoded, _ := strings.Cut(expected, " ")
		decoded, decodeErr := base64.StdEncoding.DecodeString(encoded)
		if decodeErr != nil {
			t.Fatal(decodeErr)
		}
		hash := sha256.Sum256(decoded)
		fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(hash[:])
		output, err = exec.Command(keygen, "-l", "-f", path).CombinedOutput()
		if err != nil || !strings.Contains(string(output), fingerprint) {
			t.Fatalf("OpenSSH did not recognize the fixture's public envelope: %v: %s", err, output)
		}
		t.Log("verified with OpenSSH public fingerprint because of the inherited sandbox ACL")
		return
	}
	if err != nil {
		t.Fatalf("OpenSSH did not read the generated fixture: %v: %s", err, output)
	}
	got := strings.TrimSpace(string(output))
	if got != expected+" "+syntheticKeyFilename && got != expected {
		t.Fatal("OpenSSH returned a different public key")
	}
}

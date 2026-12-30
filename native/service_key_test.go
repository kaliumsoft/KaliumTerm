package native

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/pem"
	"golang.org/x/crypto/ssh"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kaliumterm/storage"
)

func TestImportKeyCreatesRecord(t *testing.T) {
	entry, private, err := generateKey("Ed25519", "original")
	if err != nil {
		t.Fatal(err)
	}
	defer clear(private)
	secret, err := ssh.ParseRawPrivateKey(private)
	if err != nil {
		t.Fatal(err)
	}
	locked, err := ssh.MarshalPrivateKeyWithPassphrase(secret, "original", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	encrypted := pem.EncodeToMemory(locked)
	defer clear(encrypted)
	for _, kind := range []string{"private", "encrypted", "public"} {
		t.Run(kind, func(t *testing.T) {
			store, err := storage.OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			w := &workspace{store: store}
			raw := private
			if kind == "public" {
				raw = []byte(entry.Public)
			} else if kind == "encrypted" {
				raw = encrypted
			}
			data, err := w.importKey("Imported", raw)
			if err != nil {
				t.Fatal(err)
			}
			if len(data.Keys) != 1 || data.Keys[0].Label != "Imported" || data.Keys[0].Kind != "ssh-ed25519" || strings.Join(strings.Fields(data.Keys[0].Public)[:2], " ") != strings.Join(strings.Fields(entry.Public)[:2], " ") {
				t.Fatalf("imported key: %+v", data.Keys)
			}
			path, _ := store.KeyPath(data.Keys[0].ID)
			saved, err := os.ReadFile(path)
			if kind != "public" {
				if err != nil || !bytes.Equal(saved, raw) {
					t.Fatalf("private file: %v", err)
				}
			} else if !os.IsNotExist(err) {
				t.Fatalf("public import created a private file: %v", err)
			}
			for _, invalid := range [][]byte{[]byte("invalid"), []byte(entry.Public + "\n" + entry.Public), make([]byte, (1<<20)+1)} {
				if _, err := w.importKey("Invalid", invalid); err == nil {
					t.Fatal("accepted invalid key")
				}
			}
			if _, err := w.importKey(" ", raw); err == nil {
				t.Fatal("accepted blank label")
			}
			if len(store.Snapshot().Keys) != 1 {
				t.Fatal("invalid import changed records")
			}
		})
	}
}

func TestReplacedKeyUpdatesPublicKey(t *testing.T) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		t.Skip("ssh-keygen not installed")
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	data, err := w.generateKey("box", "RSA")
	if err != nil {
		t.Fatal(err)
	}
	for _, passphrase := range []string{"", "secret"} {
		path := filepath.Join(t.TempDir(), "key")
		if out, err := exec.Command(keygen, "-q", "-t", "ed25519", "-N", passphrase, "-f", path).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		private, _ := os.ReadFile(path)
		public, _ := os.ReadFile(path + ".pub")
		if err := w.importPrivateKey(data.Keys[0].ID, private); err != nil {
			t.Fatal(err)
		}
		got, want := strings.Fields(store.Snapshot().Keys[0].Public), strings.Fields(string(public))
		if len(got) < 2 || got[1] != want[1] || store.Snapshot().Keys[0].Kind != "ssh-ed25519" {
			t.Errorf("passphrase %q: %+v, want %s", passphrase, store.Snapshot().Keys[0], public)
		}
	}
}

func TestNativeKeyImport(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, kind := range []string{"Ed25519", "RSA"} {
		entry, raw, err := generateKey(kind, "test")
		if err != nil {
			t.Fatal(err)
		}
		public, err := validatePrivateKey(raw)
		if err != nil || public+" test" != entry.Public {
			t.Fatal(kind, err)
		}
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub, err := ssh.NewPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	for _, locked := range []bool{false, true} {
		var block *pem.Block
		if locked {
			block, err = ssh.MarshalPrivateKeyWithPassphrase(key, "", []byte("pass"))
		} else {
			block, err = ssh.MarshalPrivateKey(key, "")
		}
		if err != nil {
			t.Fatal(err)
		}
		public, err := validatePrivateKey(pem.EncodeToMemory(block))
		if err != nil || public+"\n" != string(ssh.MarshalAuthorizedKey(pub)) {
			t.Fatal(locked, err)
		}
	}
	if _, err = validatePrivateKey(ssh.MarshalAuthorizedKey(pub)); err == nil {
		t.Fatal("accepted public key")
	}
}

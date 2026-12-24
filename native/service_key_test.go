package native

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"kyroterm/storage"
)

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

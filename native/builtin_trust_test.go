package native

import (
	"context"
	"errors"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/storage"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestBuiltinTrust(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	other := startSSHServer(t, "127.0.0.1", "password")
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(server.key))
	if err != nil {
		t.Fatal(err)
	}
	o := tr.Options{Host: "host.test", Port: 2222}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 2222}
	hash := knownhosts.HashHostname("[host.test]:2222")
	mine, theirs, revoked := hash+" "+server.key, hash+" "+other.key, "@revoked * "+server.key
	for _, tc := range []struct {
		name, pin, line, second string
		accept, prompt, changed bool
	}{
		{name: "unknown", prompt: true},
		{name: "pin", pin: server.key, accept: true},
		{name: "changed", pin: other.key, prompt: true, changed: true},
		{name: "hashed", line: mine, accept: true},
		{name: "mismatch", line: theirs, prompt: true, changed: true},
		{name: "one file disagrees", line: mine, second: theirs, prompt: true, changed: true},
		{name: "conflict", pin: server.key, line: theirs, accept: true},
		{name: "pin conflict", pin: other.key, line: mine, prompt: true, changed: true},
		{name: "revoked", pin: server.key, line: revoked},
		{name: "revoked unpinned", line: revoked},
		{name: "revoked after mismatch", line: theirs, second: revoked},
		{name: "revoked after pin mismatch", pin: other.key, line: theirs, second: revoked},
		{name: "invalid", pin: server.key, line: "bad"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			files := []string{filepath.Join(dir, "known_hosts"), filepath.Join(dir, "known_hosts2")}
			writeFile(t, files[0], tc.line+"\n", 0600)
			writeFile(t, files[1], tc.second+"\n", 0600)
			var pins []storage.KnownHost
			if tc.pin != "" {
				pins = []storage.KnownHost{{Host: o.Host, Port: o.Port, Key: tc.pin}}
			}
			err := verifyBuiltin(o, remote, key, pins, files)
			var ask *hostKeyError
			if (err == nil) != tc.accept || errors.As(err, &ask) != tc.prompt {
				t.Fatal(err)
			}
			if ask != nil && (ask.options.presentedKey != server.key || ask.problem.Changed != tc.changed) {
				t.Fatal(ask)
			}
		})
	}
}

// Replacing a key saves a pin, which then decides; known_hosts stays as it is.
func TestBuiltinReplacedHostKey(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password")
	other := startSSHServer(t, "127.0.0.1", "password")
	key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(server.key))
	if err != nil {
		t.Fatal(err)
	}
	o := tr.Options{Host: "host.test", Port: 22}
	remote := &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 22}
	path, line := filepath.Join(t.TempDir(), "known_hosts"), "host.test "+other.key+"\n"
	writeFile(t, path, line, 0600)
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	var ask *hostKeyError
	if err = verifyBuiltin(o, remote, key, nil, []string{path}); !errors.As(err, &ask) || !ask.problem.Changed {
		t.Fatal(err)
	}
	data, err := w.trustHostKeys(o.Host, o.Port, []scannedHostKey{{KnownHost: storage.KnownHost{Key: ask.options.presentedKey}}}, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = verifyBuiltin(o, remote, key, data.KnownHosts, []string{path}); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != line {
		t.Fatalf("known_hosts changed: %q, %v", after, err)
	}
}

// A server's RSA key is negotiated before its ED25519 key, unless only the
// latter is known.
func TestBuiltinKnownKeyType(t *testing.T) {
	server := startSSHServer(t, "127.0.0.1", "password", "rsa-host-key")
	line := knownhosts.Normalize(net.JoinHostPort(server.host, strconv.Itoa(int(server.port)))) + " "
	for _, tc := range []struct{ name, pin, file string }{
		{name: "pinned ed25519", pin: server.key},
		{name: "known_hosts ed25519", file: server.key},
		{name: "pinned rsa", pin: server.rsa},
		{name: "known_hosts rsa", file: server.rsa},
		{name: "pin over known_hosts", pin: server.key, file: server.rsa},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ssh := tempHome(t)
			if tc.file != "" {
				writeFile(t, filepath.Join(ssh, "known_hosts"), line+tc.file+"\n", 0600)
			}
			store, err := storage.OpenStore(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if tc.pin != "" {
				if err := store.Update(func(d *storage.Data) error {
					d.KnownHosts = []storage.KnownHost{{Host: server.host, Port: server.port, Key: tc.pin}}
					return nil
				}); err != nil {
					t.Fatal(err)
				}
			}
			w := &workspace{store: store}
			b := w.builtinBackend(func(context.Context, string, bool) (string, bool) { return "right", true }, nil)
			client, err := b.Dial(t.Context(), tr.Options{Host: server.host, Port: server.port, User: "al"})
			if err != nil {
				t.Fatal(err)
			}
			client.Close()
		})
	}
}

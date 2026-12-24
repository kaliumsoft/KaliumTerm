package native

import (
	"errors"
	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
	tr "kyroterm/internal/sshtransport"
	"kyroterm/storage"
	"net"
	"path/filepath"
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
	for _, tc := range []struct {
		name, pin, line string
		accept, prompt  bool
	}{
		{"unknown", "", "", false, true}, {"pin", server.key, "", true, false}, {"changed", other.key, "", false, true},
		{"hashed", "", hash + " " + server.key, true, false}, {"conflict", server.key, hash + " " + other.key, false, false},
		{"pin conflict", other.key, hash + " " + server.key, false, false}, {"revoked", server.key, "@revoked * " + server.key, false, false},
		{"invalid", server.key, "bad", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "known_hosts")
			writeFile(t, path, tc.line+"\n", 0600)
			var pins []storage.KnownHost
			if tc.pin != "" {
				pins = []storage.KnownHost{{Host: o.Host, Port: o.Port, Key: tc.pin}}
			}
			err := verifyBuiltin(o, remote, key, pins, []string{path})
			var ask *hostKeyError
			if (err == nil) != tc.accept || errors.As(err, &ask) != tc.prompt {
				t.Fatal(err)
			}
			if ask != nil && (ask.options.presentedKey != server.key || ask.problem.Changed != (tc.pin != "")) {
				t.Fatal(ask)
			}
		})
	}
}

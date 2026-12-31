package native

import (
	"bytes"
	"crypto/ed25519"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"

	"kaliumterm/i18n"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/storage"
)

func standardTrustFiles() ([]string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	system := "/etc/ssh"
	if runtime.GOOS == "windows" {
		root := os.Getenv("ProgramData")
		if !filepath.IsAbs(root) {
			return nil, errors.New(i18n.T("cannot locate system SSH trust files. Select System OpenSSH"))
		}
		system = filepath.Join(root, "ssh")
	}
	var files []string
	for _, suffix := range []string{"", "2"} {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"+suffix), filepath.Join(system, "ssh_known_hosts"+suffix))
	}
	return files, nil
}

// Check each source separately. A match must never mask another file's
// revocation. KaliumTerm's pins decide alone for a pinned host, as knownHostsArgs
// has ssh do; otherwise a mismatch in any file counts over a match in another.
func verifyBuiltin(o tr.Options, remote net.Addr, key ssh.PublicKey, pins []storage.KnownHost, files []string) error {
	address := net.JoinHostPort(strings.ToLower(o.Host), strconv.Itoa(int(o.Port)))
	if _, ok := key.(*ssh.Certificate); ok {
		return errors.New(i18n.T("host certificates require System OpenSSH"))
	}
	var pinned, match, external, mismatch bool
	for _, pin := range pins {
		if !sameKnownHost(pin, o.Host, o.Port) {
			continue
		}
		pinned = true
		saved, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(pin.Key))
		if err != nil || len(options) > 0 || len(rest) > 0 {
			return errors.New(i18n.T("invalid KaliumTerm host key. Check Known hosts"))
		}
		match = match || bytes.Equal(saved.Marshal(), key.Marshal())
	}
	for _, path := range files {
		check, err := knownhosts.New(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf(i18n.T("cannot read %s. Check the file or select System OpenSSH: %w"), path, err)
		}
		err = check(address, remote, key)
		var known *knownhosts.KeyError
		switch {
		case err == nil:
			external = true
		case errors.As(err, &known):
			mismatch = mismatch || len(known.Want) > 0
		default:
			return fmt.Errorf(i18n.T("cannot accept the host key for %s from %s (%s %s): %w"), address, path, key.Type(), ssh.FingerprintSHA256(key), err)
		}
	}
	if match || !pinned && external && !mismatch {
		return nil
	}
	problem := hostKeyProblem{Host: o.Host, Port: o.Port, Changed: pinned || mismatch, Fingerprint: ssh.FingerprintSHA256(key), KeyType: key.Type()}
	return &hostKeyError{problem: problem, error: fmt.Errorf(i18n.T("verify host key for %s (%s %s)"), address, problem.KeyType, problem.Fingerprint), options: sessionOptions{presentedKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))}}
}

// knownPublicKeys returns the keys verifyBuiltin compares a server's
// with: those of the pins of a pinned host, otherwise those in files.
func knownPublicKeys(o tr.Options, pins []storage.KnownHost, files []string) []ssh.PublicKey {
	var keys []ssh.PublicKey
	var pinned bool
	for _, pin := range pins {
		if !sameKnownHost(pin, o.Host, o.Port) {
			continue
		}
		pinned = true
		if key, _, _, _, err := ssh.ParseAuthorizedKey([]byte(pin.Key)); err == nil {
			keys = append(keys, key)
		}
	}
	if pinned {
		return keys
	}
	// knownhosts has no lookup: check a key no host has, and read what it wants.
	nobody, err := ssh.NewPublicKey(ed25519.PublicKey(make([]byte, ed25519.PublicKeySize)))
	if err != nil {
		return nil
	}
	address := net.JoinHostPort(strings.ToLower(o.Host), strconv.Itoa(int(o.Port)))
	for _, path := range files {
		check, err := knownhosts.New(path)
		if err != nil {
			continue // verifyBuiltin reports it
		}
		var known *knownhosts.KeyError
		if errors.As(check(address, &net.TCPAddr{}, nobody), &known) {
			for _, want := range known.Want {
				keys = append(keys, want.Key)
			}
		}
	}
	return keys
}

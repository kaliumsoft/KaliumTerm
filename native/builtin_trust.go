package native

import (
	"bytes"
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

	tr "kyroterm/internal/sshtransport"
	"kyroterm/storage"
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
			return nil, errors.New("cannot locate system SSH trust files. Select System OpenSSH")
		}
		system = filepath.Join(root, "ssh")
	}
	var files []string
	for _, suffix := range []string{"", "2"} {
		files = append(files, filepath.Join(home, ".ssh", "known_hosts"+suffix), filepath.Join(system, "ssh_known_hosts"+suffix))
	}
	return files, nil
}

// Check each source separately. A match must never mask another file's rejection.
func verifyBuiltin(o tr.Options, remote net.Addr, key ssh.PublicKey, pins []storage.KnownHost, files []string) error {
	address := net.JoinHostPort(strings.ToLower(o.Host), strconv.Itoa(int(o.Port)))
	if _, ok := key.(*ssh.Certificate); ok {
		return errors.New("host certificates require System OpenSSH")
	}
	var pinned, match, external bool
	for _, pin := range pins {
		if !sameKnownHost(pin, o.Host, o.Port) {
			continue
		}
		pinned = true
		saved, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(pin.Key))
		if err != nil || len(options) > 0 || len(rest) > 0 {
			return errors.New("invalid KyroTerm host key. Check Known hosts")
		}
		match = match || bytes.Equal(saved.Marshal(), key.Marshal())
	}
	for _, path := range files {
		check, err := knownhosts.New(path)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return fmt.Errorf("cannot read %s. Check the file or select System OpenSSH: %w", path, err)
		}
		err = check(address, remote, key)
		if err == nil {
			external = true
			continue
		}
		var unknown *knownhosts.KeyError
		if errors.As(err, &unknown) && len(unknown.Want) == 0 {
			continue
		}
		return fmt.Errorf("host key conflict or revocation for %s in %s (%s %s): %w", address, path, key.Type(), ssh.FingerprintSHA256(key), err)
	}
	if match || external && !pinned {
		return nil
	}
	if external {
		return fmt.Errorf("KyroTerm and known_hosts disagree about %s. Verify both before connecting", address)
	}
	problem := hostKeyProblem{Host: o.Host, Port: o.Port, Changed: pinned, Fingerprint: ssh.FingerprintSHA256(key), KeyType: key.Type()}
	return &hostKeyError{problem: problem, error: fmt.Errorf("verify host key for %s (%s %s)", address, problem.KeyType, problem.Fingerprint), options: sessionOptions{presentedKey: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(key)))}}
}

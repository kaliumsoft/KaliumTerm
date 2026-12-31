package native

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"kaliumterm/console"
	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// sshPathOption writes path for an ssh option value in quotes, which
// expands % tokens and takes \ as an escape. A $ stays as it is: ssh only
// expands ${NAME}, which it cannot escape.
func sshPathOption(path string) string {
	return strings.NewReplacer("\\", "/", "%", "%%").Replace(path)
}

// knownHostsArgs are the ssh arguments that check the server's key against
// KaliumTerm's known hosts, in the file path ("" without any), and also the
// user's unless KaliumTerm knows the server.
func (options sessionOptions) knownHostsArgs(path string) []string {
	if options.saveKeyTo != "" {
		return []string{"-o", "GlobalKnownHostsFile=none", "-o", "UserKnownHostsFile=\"" + sshPathOption(options.saveKeyTo) + "\""}
	}
	if path == "" {
		return nil
	}
	value := "UserKnownHostsFile=\"" + sshPathOption(path) + "\""
	if options.hasPinnedHost() {
		return []string{"-o", value, "-o", "GlobalKnownHostsFile=none"}
	}
	return []string{"-o", value + " ~/.ssh/known_hosts ~/.ssh/known_hosts2"}
}

// keyProbeArgs have ssh save a server's key and then fail to log in.
var keyProbeArgs = []string{"-N", "-T", "-o", "BatchMode=yes",
	"-o", "PreferredAuthentications=none", "-o", "PubkeyAuthentication=no",
	"-o", "PasswordAuthentication=no", "-o", "KbdInteractiveAuthentication=no",
	"-o", "StrictHostKeyChecking=accept-new", "-o", "UpdateHostKeys=no"}

// hostKeyThrough gets the key of a server behind jump hosts with ssh, logging
// in to those hosts as options do and to the server not at all.
// a direct scan would ask another machine: the one this computer finds at
// the server's address.
func (w *workspace) hostKeyThrough(ctx context.Context, problem hostKeyProblem, options sessionOptions) ([]scannedHostKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	path, cleanup, err := knownHostsFile(nil)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	options.saveKeyTo = path
	tries := secretTries{}
	var mu sync.Mutex
	options.askpass, err = serveAskpass(ctx, func(ask askpassRequest) (string, bool) {
		mu.Lock()
		defer mu.Unlock()
		return tries.next(ask.key(), append([]string{options.typed[ask.key()]}, options.savedSecrets(ask)...))
	})
	if err != nil {
		return nil, err
	}
	args := append(slices.Clone(keyProbeArgs), "-o", "ConnectTimeout=10", "-o", "ClearAllForwardings=yes")
	if algorithms := map[string]string{"ED25519": "ssh-ed25519", "RSA": "rsa-sha2-512,rsa-sha2-256",
		"ECDSA": "ecdsa-sha2-nistp256,ecdsa-sha2-nistp384,ecdsa-sha2-nistp521"}[problem.KeyType]; algorithms != "" {
		args = append(args, "-o", "HostKeyAlgorithms="+algorithms)
	}
	cmd, cleanupKeys, err := processCommand(ctx, "ssh", append(append(args, options.sshArgs...), "--", options.Destination), options)
	if err != nil {
		return nil, err
	}
	defer cleanupKeys()
	var output lastOutput
	cmd.Stderr = &output
	// The key is written during host verification, before the login fails.
	_ = cmd.Run()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := parseHostKeys(problem.Host, problem.Port, string(data))
	if len(keys) == 0 {
		return nil, fmt.Errorf(i18n.T("Host key scan failed: %s"), cmp.Or(output.String(), i18n.T("no SSH public keys returned")))
	}
	return keys, nil
}

// recoverHostKey uses the SSH client when a direct scan cannot fetch a key.
// The probe has no credentials, user configuration, or remote session.
// Its temporary host file only supplies a candidate for user approval.
func recoverHostKey(ctx context.Context, host string, port uint16) []scannedHostKey {
	path, cleanup, err := knownHostsFile(nil)
	if err != nil {
		return nil
	}
	defer cleanup()
	args := append(slices.Clone(keyProbeArgs), "-F", "none", "-p", strconv.Itoa(int(port)), "-o", "ConnectTimeout=3",
		"-o", "IdentityFile=none", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes")
	args = append(append(args, sessionOptions{saveKeyTo: path}.knownHostsArgs("")...), "--", host)
	// The key is written during host verification, before authentication fails.
	_ = console.HideWindow(exec.CommandContext(ctx, "ssh", args...)).Run()
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseHostKeys(host, port, string(data))
}

type scannedHostKey struct {
	storage.KnownHost
	Fingerprint string `json:"fingerprint"`
}

func parseHostKeys(host string, port uint16, scan string) []scannedHostKey {
	keys := []scannedHostKey{}
	seen := make(map[string]bool)
	for _, line := range strings.Split(scan, "\n") {
		fields := strings.Fields(line)
		if len(fields) != 3 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		algorithm, encoded := fields[1], fields[2]
		if !strings.HasPrefix(algorithm, "ssh-") && !strings.HasPrefix(algorithm, "ecdsa-") {
			continue
		}
		decoded, err := base64.StdEncoding.DecodeString(encoded)
		if err != nil || len(decoded) == 0 {
			continue
		}
		key := algorithm + " " + encoded
		if seen[key] {
			continue
		}
		seen[key] = true
		digest := sha256.Sum256(decoded)
		keys = append(keys, scannedHostKey{storage.KnownHost{Host: host, Port: port, Key: key}, "SHA256:" + base64.RawStdEncoding.EncodeToString(digest[:])})
	}
	return keys
}

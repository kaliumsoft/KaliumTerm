package native

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"kaliumterm/console"
	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// hostKeyProblem is an SSH connection that OpenSSH ended because the
// server's host key is not known, or differs from the one saved, under
// StrictHostKeyChecking=yes.
type hostKeyProblem struct {
	Host string
	Port uint16
	// Changed is set when a different key is saved for the host.
	Changed bool
	// Fingerprint is the key the server sent, as OpenSSH reports it for a
	// changed key ("" when it reports none).
	Fingerprint string
	// KeyType is that key's type, such as ED25519 ("" when not reported).
	KeyType string
}

var (
	terminalCSI    = regexp.MustCompile("\x1b\\[[0-?]*[ -/]*[@-~]")
	unknownHostKey = regexp.MustCompile(`No \S+ host key is known for (\S+) and you have requested strict checking`)
	changedHostKey = regexp.MustCompile(`Host key for (\S+) has changed and you have requested strict checking`)
	sentHostKey    = regexp.MustCompile(`The fingerprint for the (\S+) key sent by the remote host is\s+(SHA256:[A-Za-z0-9+/=]+)`)
)

// detectHostKeyProblem finds OpenSSH's host key verification failure in a
// session's output.
func detectHostKeyProblem(output []byte) (hostKeyProblem, bool) {
	text := terminalCSI.ReplaceAllString(string(output[max(0, len(output)-(16<<10)):]), "")
	text = strings.Join(strings.Fields(text), " ")
	if !strings.Contains(text, "Host key verification failed") {
		return hostKeyProblem{}, false
	}
	var problem hostKeyProblem
	match := changedHostKey.FindStringSubmatch(text)
	if match != nil {
		problem.Changed = true
		if sent := sentHostKey.FindStringSubmatch(text); sent != nil {
			problem.KeyType, problem.Fingerprint = sent[1], sent[2]
		}
	} else if match = unknownHostKey.FindStringSubmatch(text); match == nil {
		return hostKeyProblem{}, false
	}
	problem.Host, problem.Port = splitKnownHostName(match[1])
	if !validForwardHost(problem.Host) || len(problem.Host) > 253 {
		return hostKeyProblem{}, false
	}
	return problem, true
}

// hostPort is a host and port an SSH session connects to.
type hostPort struct {
	Host string
	Port uint16
}

// problemMatchesTargets reports whether a host key problem names one of
// the hosts a session connected to.
func problemMatchesTargets(problem hostKeyProblem, targets []hostPort) bool {
	for _, target := range targets {
		if strings.EqualFold(strings.Trim(target.Host, "[]"), problem.Host) && target.Port == problem.Port {
			return true
		}
	}
	return false
}

// resolveSSHTargets runs `ssh -G` (no network access) with a session's
// arguments and returns the host it connects to and each ProxyJump host,
// as OpenSSH resolves them from its configuration.
func resolveSSHTargets(ctx context.Context, probe []string) []hostPort {
	target, jumps, _, ok := runSSHConfigDump(ctx, probe)
	if !ok {
		return nil
	}
	targets := []hostPort{target}
	for _, jump := range jumps {
		host, port := splitJumpHost(jump)
		if host == "" || strings.HasPrefix(host, "-") {
			continue
		}
		args := []string{"-G"}
		if port != 0 {
			args = append(args, "-p", strconv.Itoa(int(port)))
		}
		if resolved, _, _, ok := runSSHConfigDump(ctx, append(args, "--", host)); ok {
			targets = append(targets, resolved)
		}
	}
	return targets
}

// runSSHConfigDump runs ssh with -G arguments and reads its resolved
// hostname, port and proxyjump. proxied is set when a jump host or a
// ProxyCommand makes the connection.
func runSSHConfigDump(ctx context.Context, args []string) (target hostPort, jumps []string, proxied, ok bool) {
	output, err := console.HideWindow(exec.CommandContext(ctx, "ssh", args...)).Output()
	if err != nil {
		return hostPort{}, nil, false, false
	}
	return parseSSHConfigDump(string(output))
}

func parseSSHConfigDump(output string) (target hostPort, jumps []string, proxied, ok bool) {
	for _, line := range strings.Split(output, "\n") {
		key, value, _ := strings.Cut(strings.TrimSpace(line), " ")
		value = strings.TrimSpace(value)
		switch strings.ToLower(key) {
		case "hostname":
			target.Host = value
		case "port":
			if port, err := strconv.ParseUint(value, 10, 16); err == nil {
				target.Port = uint16(port)
			}
		case "proxyjump":
			if value != "" && !strings.EqualFold(value, "none") {
				jumps, proxied = strings.Split(value, ","), true
			}
		case "proxycommand":
			proxied = proxied || value != "" && !strings.EqualFold(value, "none")
		}
	}
	if target.Port == 0 {
		target.Port = 22
	}
	return target, jumps, proxied, target.Host != ""
}

// splitJumpHost splits a ProxyJump entry, [user@]host[:port] or
// ssh://[user@]host[:port], into host and port (0 when absent).
func splitJumpHost(jump string) (string, uint16) {
	jump = strings.TrimPrefix(strings.TrimSpace(jump), "ssh://")
	if at := strings.LastIndex(jump, "@"); at >= 0 {
		jump = jump[at+1:]
	}
	if strings.HasPrefix(jump, "[") {
		if end := strings.Index(jump, "]"); end > 0 {
			host := jump[1:end]
			if rest := jump[end+1:]; strings.HasPrefix(rest, ":") {
				if port, err := strconv.ParseUint(rest[1:], 10, 16); err == nil {
					return host, uint16(port)
				}
			}
			return host, 0
		}
	}
	if host, portText, found := strings.Cut(jump, ":"); found && !strings.Contains(portText, ":") {
		if port, err := strconv.ParseUint(portText, 10, 16); err == nil {
			return host, uint16(port)
		}
	}
	return jump, 0
}

// splitKnownHostName splits OpenSSH's name for a host, "[host]:port" for a
// port other than 22.
func splitKnownHostName(name string) (string, uint16) {
	if strings.HasPrefix(name, "[") {
		if end := strings.Index(name, "]:"); end > 0 {
			if port, err := strconv.ParseUint(name[end+2:], 10, 16); err == nil && port != 0 {
				return name[1:end], uint16(port)
			}
		}
	}
	return strings.Trim(name, "[]"), 22
}

func sameKnownHost(key storage.KnownHost, host string, port uint16) bool {
	keyPort := key.Port
	if keyPort == 0 {
		keyPort = 22
	}
	return strings.EqualFold(strings.Trim(key.Host, "[]"), host) && keyPort == port
}

// savedHostKeys reports whether KaliumTerm has keys saved for host and port.
func (w *workspace) savedHostKeys(host string, port uint16) bool {
	for _, key := range w.snapshot().KnownHosts {
		if sameKnownHost(key, host, port) {
			return true
		}
	}
	return false
}

// scanForProblem scans the keys of the host a problem names. For a
// changed key OpenSSH reported, only the scanned keys matching it are
// kept, so that the scan cannot offer a key the connection did not see.
func (w *workspace) scanForProblem(ctx context.Context, problem hostKeyProblem, options sessionOptions) ([]scannedHostKey, error) {
	keys, err := w.scanAsConnected(ctx, problem, options)
	if err != nil {
		return nil, err
	}
	return keysForProblem(problem, keys)
}

// scanAsConnected scans the keys of the host a problem names the way a
// connection with options reaches it: through its jump hosts or
// ProxyCommand, or directly.
func (w *workspace) scanAsConnected(ctx context.Context, problem hostKeyProblem, options sessionOptions) ([]scannedHostKey, error) {
	for i, hop := range append(slices.Clone(options.jumps), options) {
		target, _, proxied, ok := runSSHConfigDump(ctx, hop.probe())
		if ok && problemMatchesTargets(problem, []hostPort{target}) && (i > 0 || proxied) {
			hop.jumps, hop.typed = options.jumps[:i], options.typed
			return w.hostKeyThrough(ctx, problem, hop)
		}
	}
	keys, err := w.scanHostKeys(ctx, problem.Host, problem.Port)
	if err != nil && ctx.Err() == nil {
		if fallback := recoverHostKey(ctx, problem.Host, problem.Port); len(fallback) > 0 {
			return fallback, nil
		}
	}
	return keys, err
}

// scanSavedHost scans the keys of a saved SSH host.
func (w *workspace) scanSavedHost(ctx context.Context, id string) ([]scannedHostKey, error) {
	options, err := w.prepareFileTarget(fileTarget{Host: id})
	if err != nil {
		return nil, err
	}
	if options.nativeSSH != nil {
		return w.discoverKeys(ctx, *options.nativeSSH)
	}
	target, _, _, ok := runSSHConfigDump(ctx, options.probe())
	if !ok {
		return w.scanHostKeys(ctx, options.Address, options.Port)
	}
	return w.scanAsConnected(ctx, hostKeyProblem{Host: target.Host, Port: target.Port}, options)
}

// keysForProblem keeps the scanned keys that match the key OpenSSH
// reported the server sent, when it reported one.
func keysForProblem(problem hostKeyProblem, keys []scannedHostKey) ([]scannedHostKey, error) {
	if problem.Changed && problem.Fingerprint == "" {
		return nil, errors.New(i18n.T("OpenSSH did not report the key the server sent, so a changed key cannot be matched. Verify the new key independently, then edit the known hosts list."))
	}
	if problem.Fingerprint == "" {
		return keys, nil
	}
	var matching []scannedHostKey
	for _, key := range keys {
		if key.Fingerprint == problem.Fingerprint {
			matching = append(matching, key)
		}
	}
	if len(matching) == 0 {
		return nil, fmt.Errorf(i18n.T("The scanned keys do not match the key the server sent (%s)"), problem.Fingerprint)
	}
	return matching, nil
}

// trustHostKeys saves keys for a host in KaliumTerm's known hosts. replace
// first removes the keys saved for that host and port.
func (w *workspace) trustHostKeys(host string, port uint16, keys []scannedHostKey, replace bool) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	// Read and write in one Update, so that two prompts accepted at once
	// both keep their keys.
	err := w.store.Update(func(data *storage.Data) error {
		known := []storage.KnownHost{}
		for _, key := range data.KnownHosts {
			if !replace || !sameKnownHost(key, host, port) {
				known = append(known, key)
			}
		}
		for _, key := range keys {
			entry := storage.KnownHost{Host: host, Port: port, Key: key.Key}
			if !slices.ContainsFunc(known, func(existing storage.KnownHost) bool {
				return sameKnownHost(existing, host, port) && existing.Key == entry.Key
			}) {
				known = append(known, entry)
			}
		}
		data.KnownHosts = known
		return nil
	})
	if err != nil {
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

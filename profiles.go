package main

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

func sshDestination(username, address string) string {
	if strings.Contains(address, ":") && !strings.HasPrefix(address, "[") {
		address = "[" + address + "]"
	}
	if username == "" {
		return address
	}
	return username + "@" + address
}

func (w *workspace) prepareSession(options *sessionOptions) error {
	settings := DefaultSettings()
	if w.store != nil {
		data := w.store.Snapshot()
		settings = data.Settings
		options.workspaceKeys = data.KnownHosts
	}
	options.termType = settings.TermType
	options.localShell = settings.LocalShell
	options.skipCloseConfirm = settings.SkipCloseConfirm
	if options.RuleID != "" || options.HostID != "" {
		if w.store == nil {
			return fmt.Errorf("saved profiles are unavailable")
		}
		data := w.store.Snapshot()
		var rule *Rule
		for _, candidate := range data.Rules {
			if options.RuleID == candidate.ID {
				rule = &candidate
				options.HostID = rule.HostID
				break
			}
		}
		if options.RuleID != "" && rule == nil {
			return fmt.Errorf("forwarding rule not found")
		}
		host, ok := w.store.Host(options.HostID)
		if !ok {
			return fmt.Errorf("saved host not found")
		}
		options.title = host.Label
		options.Address = host.Address
		options.Port = host.Port
		options.Protocol = strings.ToLower(string(host.Protocol))
		options.latin1 = host.Latin1
		options.skipCloseConfirm = host.SkipCloseConfirm
		if host.TermType != "" {
			options.termType = host.TermType
		}
		options.credentials[0] = host.ID
		if options.Protocol == "" {
			options.Protocol = "ssh"
		}
		if (rule != nil || options.SFTP) && options.Protocol != "ssh" {
			return fmt.Errorf("file transfers and forwarding require an SSH host")
		}
		switch options.Protocol {
		case "serial":
			options.Port, options.Baud = 0, int(host.Baud)
		case "local":
			// A local session is the one with no protocol and no destination.
			options.Protocol, options.Address, options.Port = "", "", 0
			if host.Shell != "" {
				options.localShell = host.Shell
			}
			options.title = host.Title()
		}
		if options.Protocol == "ssh" {
			username, keyID := host.Username, host.KeyID
			if host.IdentityID != nil {
				for _, identity := range data.Identities {
					if identity.ID == *host.IdentityID {
						if username == "" {
							username = identity.Username
						}
						if keyID == nil {
							keyID = identity.KeyID
						}
						options.credentials[1] = identity.ID
						break
					}
				}
			}
			options.Destination = sshDestination(username, host.Address)
			if keyID != nil {
				path, err := w.store.KeyPath(*keyID)
				if err != nil {
					return err
				}
				// Repairs key files saved with an inherited ACL, which Windows OpenSSH rejects.
				_ = restrictToOwner(path)
				options.sshArgs = append(options.sshArgs, "-i", path)
				options.keyPath = path
				options.credentials[2] = *keyID
			}
			if host.JumpID != nil {
				jumps, err := w.jumpChain(host.ID, *host.JumpID)
				if err != nil {
					return err
				}
				options.sshArgs = append(options.sshArgs, "-J", jumps)
			}
			if host.StartupSnippet != nil && !options.SFTP && rule == nil {
				for _, snippet := range data.Snippets {
					if snippet.ID == *host.StartupSnippet {
						options.startup = snippet.Script
						break
					}
				}
			}
			if options.title == "" {
				options.title = options.Destination
			}
			if options.SFTP {
				options.title = "SFTP · " + options.title
			}
			if rule != nil {
				args, err := forwardingArgs(*rule)
				if err != nil {
					return err
				}
				options.sshArgs = append(options.sshArgs, args...)
				if rule.Label != "" {
					options.title = rule.Label
				}
				options.title = "Forward · " + options.title
			}
		}
	}
	switch options.Protocol {
	case "", "ssh":
		if options.Protocol == "ssh" && options.Destination == "" {
			options.Destination = options.Address
			if options.Destination == "" {
				return fmt.Errorf("enter an SSH host")
			}
		}
		if options.Port != 0 && options.Destination != "" {
			options.sshArgs = append(options.sshArgs, "-o", fmt.Sprintf("Port=%d", options.Port))
		}
		if options.SFTP && options.Destination == "" {
			return fmt.Errorf("enter an SSH host for SFTP")
		}
		if options.Destination != "" && settings.KeepaliveSecs > 0 {
			options.sshArgs = append(options.sshArgs, "-o", fmt.Sprintf("ServerAliveInterval=%d", settings.KeepaliveSecs))
		}
		for index, id := range options.credentials {
			if id != "" {
				if value, err := getCredential(id); err != nil || value == "" {
					options.credentials[index] = ""
				}
			}
		}
		_, _, err := options.command()
		return err
	case "telnet":
		if options.Port == 0 {
			options.Port = 23
		}
		if options.Address == "" || strings.ContainsAny(options.Address, " \r\n\t") {
			return fmt.Errorf("enter a Telnet hostname or IP address")
		}
	case "serial":
		if options.Baud == 0 {
			options.Baud = int(settings.Serial.Baud)
		}
		if options.Address == "" {
			options.Address = settings.Serial.Path
		}
		if options.Address == "" || options.Baud < 1 {
			return fmt.Errorf("enter a serial device and baud rate")
		}
		options.serial = serialConfig{Device: options.Address, Baud: options.Baud, DataBits: int(settings.Serial.DataBits), StopBits: int(settings.Serial.StopBits), Parity: settings.Serial.Parity, Flow: settings.Serial.Flow}
		options.latin1 = options.latin1 || settings.Serial.Latin1
	default:
		return fmt.Errorf("unknown connection protocol")
	}
	return nil
}

// removeStaleKnownHostsFiles removes the host files of sessions that never
// cleaned up, as after a crash. A day old, no running session reads one:
// ssh reads it only when it connects.
func removeStaleKnownHostsFiles() {
	paths, _ := filepath.Glob(filepath.Join(os.TempDir(), "kyroterm-known-hosts-*"))
	for _, path := range paths {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.Remove(path)
		}
	}
}

func knownHostsFile(keys []KnownHost) (string, func(), error) {
	file, err := os.CreateTemp("", "kyroterm-known-hosts-*")
	if err != nil {
		return "", nil, err
	}
	path := file.Name()
	cleanup := func() { _ = os.Remove(path) }
	for _, key := range keys {
		host := strings.Trim(key.Host, "[]")
		parts := strings.Fields(key.Key)
		if !validForwardHost(host) || len(parts) < 2 {
			continue
		}
		if _, err := base64.StdEncoding.DecodeString(parts[1]); err != nil {
			continue
		}
		if port := key.Port; port != 0 && port != 22 {
			host = "[" + host + "]:" + strconv.Itoa(int(port))
		}
		if _, err := fmt.Fprintln(file, host, parts[0], parts[1]); err != nil {
			_ = file.Close()
			cleanup()
			return "", nil, err
		}
	}
	if err := file.Close(); err != nil {
		cleanup()
		return "", nil, err
	}
	return path, cleanup, nil
}

func (options sessionOptions) hasPinnedHost() bool {
	host := options.Destination
	if _, address, found := strings.Cut(host, "@"); found {
		host = address
	}
	host = strings.Trim(host, "[]")
	port := options.Port
	if port == 0 {
		port = 22
	}
	for _, key := range options.workspaceKeys {
		keyPort := key.Port
		if keyPort == 0 {
			keyPort = 22
		}
		if keyPort == port && strings.EqualFold(strings.Trim(key.Host, "[]"), host) {
			return true
		}
	}
	return false
}

func runAskpass() bool {
	if address := os.Getenv("KYROTERM_ASKPASS_ADDRESS"); address != "" && len(os.Args) == 2 {
		if os.Getenv("SSH_ASKPASS_PROMPT") == "none" { // a notice, such as to touch a security key
			return true
		}
		secret, ok := askApp(address, os.Args[1])
		if !ok {
			os.Exit(1)
		}
		fmt.Println(secret)
		return true
	}
	host := os.Getenv("KYROTERM_ASKPASS_HOST")
	identity := os.Getenv("KYROTERM_ASKPASS_IDENTITY")
	key := os.Getenv("KYROTERM_ASKPASS_KEY")
	if host == "" && identity == "" && key == "" {
		return false
	}
	if len(os.Args) != 2 {
		os.Exit(1)
	}
	ids := askpassIDs(os.Args[1], os.Getenv("KYROTERM_ASKPASS_DESTINATION"), os.Getenv("KYROTERM_ASKPASS_KEY_PATH"), host, identity, key)
	for _, id := range ids {
		if id != "" {
			if secret, err := getCredential(id); err == nil && secret != "" {
				fmt.Println(secret)
				return true
			}
		}
	}
	os.Exit(1)
	return true
}

// askpassIDs are the saved credentials that may answer an ssh prompt for
// destination: the key's passphrase for its own key file, or the host's or
// identity's password for that very user and host. Others get none.
func askpassIDs(prompt, destination, keyPath, host, identity, key string) []string {
	originalPrompt := strings.TrimSpace(prompt)
	lowered := strings.ToLower(originalPrompt)
	user, address, explicitUser := strings.Cut(strings.ToLower(destination), "@")
	if !explicitUser {
		address = user
	}
	askedFor, passwordPrompt := strings.CutSuffix(lowered, "'s password:")
	askedUser, askedHost, hasUser := strings.Cut(askedFor, "@")
	if keyPath != "" && strings.HasPrefix(originalPrompt, "Enter passphrase for key '") &&
		strings.HasSuffix(originalPrompt, "'"+keyPath+"':") {
		return []string{key}
	}
	if passwordPrompt && hasUser && askedHost == strings.Trim(address, "[]") && (!explicitUser || askedUser == user) {
		return []string{host, identity}
	}
	return nil
}
func (w *workspace) jumpChain(origin, id string) (string, error) {
	visited := map[string]bool{origin: true}
	var chain []string
	for id != "" {
		if visited[id] || len(chain) >= 16 {
			return "", fmt.Errorf("invalid jump host chain")
		}
		visited[id] = true
		host, ok := w.store.Host(id)
		if !ok || host.Protocol != ProtocolSSH {
			return "", fmt.Errorf("SSH jump host not found")
		}
		target := sshDestination(host.Username, host.Address)
		if !destinationPattern.MatchString(target) {
			return "", fmt.Errorf("invalid jump host address")
		}
		if host.Port != 0 {
			target += ":" + strconv.Itoa(int(host.Port))
		}
		chain = append([]string{target}, chain...)
		id = ""
		if host.JumpID != nil {
			id = *host.JumpID
		}
	}
	return strings.Join(chain, ","), nil
}

func forwardingArgs(rule Rule) ([]string, error) {
	bind := strings.Trim(rule.BindAddress, "[]")
	if bind == "" {
		bind = "127.0.0.1"
	}
	if rule.BindPort == 0 || !validForwardHost(bind) {
		return nil, fmt.Errorf("invalid forwarding bind address or port")
	}
	endpoint := net.JoinHostPort(bind, strconv.Itoa(int(rule.BindPort)))
	switch strings.ToLower(string(rule.Kind)) {
	case "dynamic":
		return []string{"-D", endpoint}, nil
	case "local", "remote":
		dest := strings.Trim(rule.DestHost, "[]")
		if !validForwardHost(dest) || rule.DestPort == 0 {
			return nil, fmt.Errorf("invalid forwarding destination")
		}
		flag := "-L"
		if strings.EqualFold(string(rule.Kind), "remote") {
			flag = "-R"
		}
		return []string{flag, endpoint + ":" + net.JoinHostPort(dest, strconv.Itoa(int(rule.DestPort)))}, nil
	default:
		return nil, fmt.Errorf("unknown forwarding type")
	}
}

func validForwardHost(host string) bool {
	return net.ParseIP(host) != nil || (!strings.ContainsAny(host, "@[]") && destinationPattern.MatchString(host))
}

func saveRecord[T any](method, id string, decode func(any) error, records *[]T, idOf func(*T) *string) error {
	var value T
	if method == http.MethodPost {
		if err := decode(&value); err != nil {
			return err
		}
		id = *idOf(&value)
		if id == "" {
			var random [16]byte
			if _, err := rand.Read(random[:]); err != nil {
				return err
			}
			id = hex.EncodeToString(random[:])
			*idOf(&value) = id
		}
	}
	for index := range *records {
		if *idOf(&(*records)[index]) == id {
			if method == http.MethodDelete {
				*records = append((*records)[:index], (*records)[index+1:]...)
			} else {
				(*records)[index] = value
			}
			return nil
		}
	}
	if method == http.MethodDelete {
		return fmt.Errorf("record not found")
	}
	*records = append(*records, value)
	return nil
}

func openWorkspaceStore() (*Store, error) {
	if dir := os.Getenv("KYROTERM_DATA"); dir != "" {
		return OpenStore(dir)
	}
	return OpenStore("")
}

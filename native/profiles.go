package native

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"kaliumterm/credential"
	"kaliumterm/i18n"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/privatefile"
	"kaliumterm/serial"
	"kaliumterm/storage"
)

// sshDestination is the destination ssh takes: an IPv6 address has no
// brackets, which ssh would look up as a host name.
func sshDestination(username, address string) string {
	address = strings.Trim(address, "[]")
	if username == "" {
		return address
	}
	return username + "@" + address
}

// cutUser splits [user@]host as OpenSSH does, at the last @.
func cutUser(destination string) (user, address string, found bool) {
	if i := strings.LastIndex(destination, "@"); i >= 0 {
		return destination[:i], destination[i+1:], true
	}
	return "", destination, false
}

func (w *workspace) prepareSession(options *sessionOptions) error {
	settings := storage.DefaultSettings()
	if w.store != nil {
		data := w.store.Snapshot()
		settings = data.Settings
		options.workspaceKeys = data.KnownHosts
	}
	options.termType = settings.TermType
	options.keepAlive = time.Duration(min(settings.KeepaliveSecs, 3600)) * time.Second
	options.localShell = settings.LocalShell
	options.userPrompts, options.passwordPrompts = settings.TelnetUserPrompts, settings.TelnetPasswordPrompts
	options.skipCloseConfirm = settings.SkipCloseConfirm
	if options.RuleID != "" || options.HostID != "" {
		if w.store == nil {
			return errors.New(i18n.T("saved profiles are unavailable"))
		}
		data := w.store.Snapshot()
		var rule *storage.Rule
		for _, candidate := range data.Rules {
			if options.RuleID == candidate.ID {
				rule = &candidate
				options.HostID = rule.HostID
				break
			}
		}
		if options.RuleID != "" && rule == nil {
			return errors.New(i18n.T("forwarding rule not found"))
		}
		host, ok := w.store.Host(options.HostID)
		if !ok {
			return errors.New(i18n.T("saved host not found"))
		}
		options.title = host.Label
		options.Address = host.Address
		options.Port = host.Port
		options.StartTLS = host.StartTLS
		options.Protocol = strings.ToLower(string(host.Protocol))
		options.latin1 = host.Latin1
		options.skipCloseConfirm = host.SkipCloseConfirm
		if host.TermType != "" {
			options.termType = host.TermType
		}
		options.credentials[0] = host.CredentialID()
		if options.Protocol == "" {
			options.Protocol = "ssh"
		}
		if rule != nil && options.Protocol != "ssh" {
			return errors.New(i18n.T("forwarding requires an SSH host"))
		}
		switch options.Protocol {
		case storage.Protocol5250:
			options.ForwardID = host.ForwardID
			options.mainframe = host
			options.signOnUser, options.signOnSecret = midrangeLogin(host, data.Identities)
		case storage.Protocol3270:
			options.ForwardID = host.ForwardID
			options.mainframe = host
		case "telnet":
			options.telnetUser = host.Username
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
			login, err := w.sshLoginOptions(data, host)
			if err != nil {
				return err
			}
			options.Destination, options.keyPath, options.credentials = login.Destination, login.keyPath, login.credentials
			options.sshArgs = append(options.sshArgs, login.sshArgs...)
			if host.JumpID != nil {
				if *host.JumpID == "" {
					return errors.New(i18n.T("missing SSH jump host"))
				}
				options.jumps, err = w.jumpChain(data, host, *host.JumpID)
				if err != nil {
					return err
				}
			}
			switch host.SSHEngine {
			case "", "openssh":
			case "builtin":
				if strings.Contains(host.Address, "@") {
					return errors.New(i18n.T("use a direct SSH address and separate username or select System OpenSSH"))
				}
				options.nativeSSH, err = builtinOptions(*options)
				if err != nil {
					return err
				}
				options.nativeSSH.Agent = host.SSHAgent
				options.nativeSSH.Keepalive = time.Duration(min(settings.KeepaliveSecs, 3600)) * time.Second
			default:
				return fmt.Errorf(i18n.T("unknown SSH engine %q. Select System OpenSSH or Built-in SSH"), host.SSHEngine)
			}
			if host.StartupSnippet != nil && rule == nil {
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
			if rule != nil {
				if options.nativeSSH != nil {
					f, err := forwardRule(*rule)
					if err != nil {
						return err
					}
					options.nativeSSH.Rule = f
				} else {
					args, err := forwardingArgs(*rule)
					if err != nil {
						return err
					}
					options.sshArgs = append(options.sshArgs, args...)
				}
				if rule.Label != "" {
					options.title = rule.Label
				}
				options.title = "Forward · " + options.title
			}
		}
	}
	switch options.Protocol {
	case "", "ssh":
		if options.nativeSSH != nil {
			return nil
		}
		if options.Protocol == "ssh" && options.Destination == "" {
			options.Destination = options.Address
			if options.Destination == "" {
				return errors.New(i18n.T("enter an SSH host"))
			}
		}
		user, address, _ := cutUser(options.Destination)
		options.Destination = sshDestination(user, address)
		if options.Port != 0 && options.Destination != "" {
			options.sshArgs = append(options.sshArgs, "-o", fmt.Sprintf("Port=%d", options.Port))
		}
		if options.Destination != "" && settings.KeepaliveSecs > 0 {
			keepalive := []string{"-o", fmt.Sprintf("ServerAliveInterval=%d", settings.KeepaliveSecs)}
			options.sshArgs = append(options.sshArgs, keepalive...)
			for i := range options.jumps {
				options.jumps[i].sshArgs = append(options.jumps[i].sshArgs, keepalive...)
			}
		}
		dropUnsaved(&options.credentials)
		for i := range options.jumps {
			dropUnsaved(&options.jumps[i].credentials)
		}
		_, _, err := options.command()
		return err
	case "telnet":
		if options.Port == 0 {
			options.Port = 23
		}
		if options.Address == "" || strings.ContainsAny(options.Address, " \r\n\t") {
			return errors.New(i18n.T("enter a Telnet hostname or IP address"))
		}
	case storage.Protocol3270:
		options.latin1 = false
		if options.Port == 0 {
			options.Port = storage.Default3270Port
		}
		if options.Address == "" || strings.ContainsAny(options.Address, " \r\n\t") {
			return errors.New(i18n.T("enter a TN3270 hostname or IP address"))
		}
	case storage.Protocol5250:
		options.latin1 = false
		if options.Port == 0 {
			options.Port = storage.Default5250Port
		}
		if options.Address == "" || strings.ContainsAny(options.Address, " \r\n\t") {
			return errors.New(i18n.T("enter a TN5250 hostname or IP address"))
		}
	case "serial":
		if options.Baud == 0 {
			options.Baud = int(settings.Serial.Baud)
		}
		if options.Address == "" {
			options.Address = settings.Serial.Path
		}
		if options.Address == "" || options.Baud < 1 {
			return errors.New(i18n.T("enter a serial device and baud rate"))
		}
		options.serial = serial.Config{Device: options.Address, Baud: options.Baud, DataBits: int(settings.Serial.DataBits), StopBits: int(settings.Serial.StopBits), Parity: settings.Serial.Parity, Flow: settings.Serial.Flow}
		options.latin1 = options.latin1 || settings.Serial.Latin1
	default:
		return errors.New(i18n.T("unknown connection protocol"))
	}
	return nil
}

// dropUnsaved clears the records that have no secret saved.
func dropUnsaved(credentials *[3]string) {
	for i, id := range credentials {
		if id != "" {
			if value, err := credential.Get(id); err != nil || value == "" {
				credentials[i] = ""
			}
		}
	}
}

// removeStaleKnownHostsFiles removes the host files of sessions that never
// cleaned up, as after a crash. A day old, no running session reads one:
// ssh reads it only when it connects.
func removeStaleKnownHostsFiles() {
	paths, _ := filepath.Glob(filepath.Join(os.TempDir(), "kaliumterm-known-hosts-*"))
	old, _ := filepath.Glob(filepath.Join(os.TempDir(), "kyroterm-known-hosts-*")) // from before the rename
	for _, path := range append(paths, old...) {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && time.Since(info.ModTime()) > 24*time.Hour {
			_ = os.Remove(path)
		}
	}
}

func knownHostsFile(keys []storage.KnownHost) (string, func(), error) {
	file, err := os.CreateTemp("", "kaliumterm-known-hosts-*")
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
	_, host, _ := cutUser(options.Destination)
	host = strings.Trim(host, "[]")
	port := options.Port
	if port == 0 {
		port = 22
	}
	return slices.ContainsFunc(options.workspaceKeys, func(key storage.KnownHost) bool { return sameKnownHost(key, host, port) })
}

func runAskpass() bool {
	address := os.Getenv("KALIUMTERM_ASKPASS_ADDRESS")
	if address == "" || len(os.Args) != 2 {
		return false
	}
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

// savedSecrets are the saved passwords and passphrases that may answer an
// ssh prompt of the destination, or of the jump host hop names.
func (options sessionOptions) savedSecrets(ask askpassRequest) []string {
	login := options
	if ask.Hop != "" {
		i, err := strconv.Atoi(ask.Hop)
		if err != nil || i < 0 || i >= len(options.jumps) {
			return nil
		}
		login = options.jumps[i]
	}
	c := login.credentials
	if c == [3]string{} {
		return nil
	}
	ids := askpassIDs(ask.Prompt, login.Destination, login.keyPath, c[0], c[1], c[2])
	if ids == nil {
		// The destination can be an alias; the prompt has its host name.
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if target, _, _, ok := runSSHConfigDump(ctx, login.probe()); ok {
			user, _, _ := cutUser(login.Destination)
			ids = askpassIDs(ask.Prompt, sshDestination(user, target.Host), login.keyPath, c[0], c[1], c[2])
		}
	}
	var secrets []string
	for _, id := range ids {
		if id != "" {
			if secret, err := credential.Get(id); err == nil {
				secrets = append(secrets, secret)
			}
		}
	}
	return secrets
}

// passwordPrompt is ssh's prompt for a user's password: its own, or the
// server's, which ssh heads with the user and host it logs in to. Prompts
// for other secrets, such as one-time codes, do not match.
var passwordPrompt = regexp.MustCompile(`^(?:(\S+)@([^@\s]+)'s password:|\((\S+)@([^@\s]+)\) password(?: for \S+)?:)$`)

// askpassIDs are the saved credentials that may answer an ssh prompt for
// destination: the key's passphrase for its own key file, or the host's or
// identity's password for that very user and host. Others get none.
func askpassIDs(prompt, destination, keyPath, host, identity, key string) []string {
	originalPrompt := strings.TrimSpace(prompt)
	lowered := strings.ToLower(originalPrompt)
	user, address, explicitUser := cutUser(strings.ToLower(destination))
	if keyPath != "" && strings.HasPrefix(originalPrompt, "Enter passphrase for key '") &&
		strings.HasSuffix(originalPrompt, "'"+keyPath+"':") {
		return []string{key}
	}
	if asked := passwordPrompt.FindStringSubmatch(lowered); asked != nil {
		askedUser, askedHost := asked[1]+asked[3], asked[2]+asked[4]
		if askedHost == strings.Trim(address, "[]") && (!explicitUser || askedUser == user) {
			return []string{host, identity}
		}
	}
	return nil
}

// jumpChain are the jump hosts from id on, the first one to connect to first.
func (w *workspace) jumpChain(data storage.Data, origin storage.Host, id string) ([]sessionOptions, error) {
	visited := map[string]bool{origin.ID: true}
	var chain []sessionOptions
	for id != "" {
		if visited[id] || len(chain) >= 16 {
			return nil, errors.New(i18n.T("invalid jump host chain"))
		}
		visited[id] = true
		host, ok := w.store.Host(id)
		if !ok || host.Protocol != storage.ProtocolSSH {
			return nil, errors.New(i18n.T("SSH jump host not found"))
		}
		jump, err := w.sshLoginOptions(data, host)
		if err != nil {
			return nil, err
		}
		if origin.SSHEngine == "builtin" {
			if host.SSHEngine != "builtin" || strings.Contains(host.Address, "@") {
				return nil, fmt.Errorf(i18n.T("select Built-in SSH and a direct address for jump host %s"), host.Title())
			}
			jump.nativeSSH, err = builtinOptions(jump)
			if err != nil {
				return nil, err
			}
			jump.nativeSSH.Agent = host.SSHAgent
		}
		if !destinationPattern.MatchString(jump.Destination) {
			return nil, errors.New(i18n.T("invalid jump host address"))
		}
		if jump.Port != 0 {
			jump.sshArgs = append(jump.sshArgs, "-o", fmt.Sprintf("Port=%d", jump.Port))
		}
		chain = append([]sessionOptions{jump}, chain...)
		id = ""
		if host.JumpID != nil {
			id = *host.JumpID
			if id == "" {
				return nil, errors.New(i18n.T("missing SSH jump host"))
			}
		}
	}
	return chain, nil
}

// sshLoginOptions are the destination, key and saved credentials of an SSH
// host, with what it leaves to its identity.
func (w *workspace) sshLoginOptions(data storage.Data, host storage.Host) (sessionOptions, error) {
	options := sessionOptions{Port: host.Port, workspaceKeys: data.KnownHosts, credentials: [3]string{host.CredentialID()}}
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
			return options, err
		}
		// Repairs key files saved with an inherited ACL, which Windows OpenSSH rejects.
		_ = privatefile.RestrictToOwner(path)
		options.sshArgs = append(options.sshArgs, "-i", path)
		options.keyPath = path
		options.credentials[2] = *keyID
	}
	return options, nil
}

// midrangeLogin is a TN5250 host's user name, its own or its identity's, and
// the ID of the password saved with it: the identity's, unless the host names
// another user, whose password must not be sent.
func midrangeLogin(host storage.Host, identities []storage.Identity) (user, secretID string) {
	user, secretID = host.Username, host.CredentialID()
	for _, identity := range identities {
		if host.IdentityID != nil && identity.ID == *host.IdentityID && (user == "" || strings.EqualFold(user, identity.Username)) {
			user, secretID = identity.Username, identity.ID
		}
	}
	return user, secretID
}

// midrangeSSH is SFTP to a saved TN5250 host's address. Its saved password
// is the 5250 one and is never offered to SSH.
func (w *workspace) midrangeSSH(host storage.Host) (sessionOptions, error) {
	if host.ForwardID != "" {
		return sessionOptions{}, errors.New(i18n.T("this host is reached through a port forward: use Quick connect for its files"))
	}
	login, err := w.sshLoginOptions(w.store.Snapshot(), host)
	if err != nil {
		return login, err
	}
	o := sessionOptions{Protocol: "ssh", Destination: login.Destination, Port: cmp.Or(host.SSHPort, storage.DefaultSSHPort),
		keyPath: login.keyPath, sshArgs: login.sshArgs, credentials: [3]string{"", login.credentials[1], login.credentials[2]}}
	err = w.prepareSession(&o)
	return o, err
}

func forwardingArgs(rule storage.Rule) ([]string, error) {
	f, err := forwardRule(rule)
	if err != nil {
		return nil, err
	}
	if f.Kind == "dynamic" {
		return []string{"-D", f.Bind}, nil
	}
	flag := "-L"
	if f.Kind == "remote" {
		flag = "-R"
	}
	return []string{flag, f.Bind + ":" + f.Destination}, nil
}
func forwardRule(rule storage.Rule) (*tr.Forward, error) {
	bind := strings.Trim(rule.BindAddress, "[]")
	if bind == "" {
		bind = "127.0.0.1"
	}
	if rule.BindPort == 0 || !validForwardHost(bind) {
		return nil, errors.New(i18n.T("invalid forwarding bind address or port"))
	}
	endpoint := net.JoinHostPort(bind, strconv.Itoa(int(rule.BindPort)))
	f := &tr.Forward{Kind: strings.ToLower(string(rule.Kind)), Bind: endpoint}
	switch f.Kind {
	case "dynamic":
		return f, nil
	case "local", "remote":
		dest := strings.Trim(rule.DestHost, "[]")
		if !validForwardHost(dest) || rule.DestPort == 0 {
			return nil, errors.New(i18n.T("invalid forwarding destination"))
		}
		f.Destination = net.JoinHostPort(dest, strconv.Itoa(int(rule.DestPort)))
		return f, nil
	default:
		return nil, errors.New(i18n.T("unknown forwarding type"))
	}
}

func validForwardHost(host string) bool {
	return net.ParseIP(host) != nil || (!strings.ContainsAny(host, "@[]") && destinationPattern.MatchString(host))
}

func saveRecord[T any](remove bool, id string, decode func(any) error, records *[]T, idOf func(*T) *string) error {
	var value T
	if !remove {
		if err := decode(&value); err != nil {
			return err
		}
		id = *idOf(&value)
		if id == "" {
			id = storage.NewRecordID()
			*idOf(&value) = id
		}
	}
	for index := range *records {
		if *idOf(&(*records)[index]) == id {
			if remove {
				*records = append((*records)[:index], (*records)[index+1:]...)
			} else {
				(*records)[index] = value
			}
			return nil
		}
	}
	if remove {
		return errors.New(i18n.T("record not found"))
	}
	*records = append(*records, value)
	return nil
}

package native

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"kaliumterm/credential"
	"kaliumterm/i18n"
	tr "kaliumterm/internal/sshtransport"
	"kaliumterm/internal/vt5250"
	"kaliumterm/putty"
	"kaliumterm/storage"
	"kaliumterm/termius"
)

var (
	errSessionNotFound    = i18n.Error("session not found")
	errSelectFile         = i18n.Error("select a file to download")
	errInvalidDestination = i18n.Error("invalid destination path")
)

// decodeJSON decodes exactly one JSON value without unknown fields, as
// decodeBody does for request bodies.
func decodeJSON(raw []byte, dst any) error {
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return err
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New(i18n.T("expected a single JSON value"))
	}
	return nil
}

// Sessions.

func (w *workspace) lookup(id string) *session {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessions[id]
}

// createSession validates and resolves request, then starts its session.
func (w *workspace) createSession(request sessionOptions) (sessionInfo, error) {
	return w.openSession(w.ctx, request, false, nil)
}

// openSession starts a session. replacing is a reconnect, whose ended
// session leaves the limit once the new one is shown.
func (w *workspace) openSession(ctx context.Context, request sessionOptions, replacing bool, showForward func(sessionInfo)) (sessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return sessionInfo{}, err
	}
	prepared := request
	if err := w.prepareSession(&prepared); err != nil {
		return sessionInfo{}, err
	}
	if (prepared.Protocol == storage.Protocol3270 || prepared.Protocol == storage.Protocol5250) && prepared.ForwardID != "" {
		if err := w.ensureLocalForward(ctx, prepared.ForwardID, showForward); err != nil {
			return sessionInfo{}, fmt.Errorf(i18n.T("start port forward: %w"), err)
		}
	}
	return w.create(ctx, prepared, request, replacing)
}

// writeInput sends data to the session's program. Windows shells without a
// pseudo-console read CRLF line endings.
func (s *session) writeInput(data []byte) error { return s.writeInputFrom(data, false) }

// writeInputFrom is writeInput. copied says the data was typed in another
// session, where it must not play this one's 5250 macros.
func (s *session) writeInputFrom(data []byte, copied bool) error {
	if t, ok := s.input.(*mainframeTerminal); ok {
		s.inputMu.Lock()
		var err error
		if !t.busy.Load() {
			_, err = t.Write(data)
		}
		s.inputMu.Unlock()
		return err
	}
	if runtime.GOOS == "windows" && s.local && !s.info.Interactive {
		data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		data = []byte(strings.ReplaceAll(string(data), "\n", "\r\n"))
	}
	s.inputMu.Lock()
	var err error
	if !s.noteInput(data) {
		if midrange, ok := s.input.(*vt5250.Terminal); ok && copied {
			_, err = midrange.WriteCopied(data)
		} else {
			_, err = s.input.Write(data)
		}
	}
	s.inputMu.Unlock()
	if err != nil {
		return errors.New(i18n.T("Session input is closed"))
	}
	return nil
}

func (s *session) resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return errors.New(i18n.T("Invalid terminal dimensions"))
	}
	if target, ok := s.input.(interface{ Resize(uint16, uint16) error }); ok {
		if err := target.Resize(rows, cols); err != nil {
			return err
		}
	}
	return nil
}

// closeSession forgets the session and stops its program.
func (w *workspace) closeSession(id string) error {
	w.mu.Lock()
	s := w.sessions[id]
	delete(w.sessions, id)
	w.mu.Unlock()
	if s == nil {
		return errSessionNotFound
	}
	s.cancel()
	return nil
}

// reconnectSession starts a new session with the request of an exited one.
func (w *workspace) reconnectSession(ctx context.Context, id string, showForward func(sessionInfo)) (sessionInfo, error) {
	previous := w.lookup(id)
	if previous == nil {
		return sessionInfo{}, errSessionNotFound
	}
	previous.mu.Lock()
	closed := previous.closed
	previous.mu.Unlock()
	if !closed {
		return sessionInfo{}, errors.New(i18n.T("Session is still running"))
	}
	return w.openSession(ctx, previous.reconnect, true, showForward)
}

// Saved data.

func (w *workspace) snapshot() storage.Data {
	if w.store == nil {
		return storage.DefaultData()
	}
	return w.store.Snapshot()
}

func (w *workspace) requireStore() error {
	if w.store == nil {
		return errors.New(i18n.T("saved profiles are unavailable"))
	}
	return nil
}

// saveCollection adds or replaces a record of collection from its JSON, or
// replaces the settings or the known hosts list, and returns the saved data.
// When a host is saved but the password of its old address remains, it
// returns the new data with errPasswordKept.
func (w *workspace) saveCollection(collection string, raw []byte) (storage.Data, error) {
	data, cleanupFailed, err := w.editCollection(false, collection, "", raw)
	if err == nil && cleanupFailed {
		err = errPasswordKept
	}
	return data, err
}

var errPasswordKept = i18n.Error("host saved. The old password remains in the keyring but will no longer be used for this host")

// deleteRecord deletes a record and the secrets saved for it.
// When the record is gone but a secret remains, it returns the new data
// with errSecretKept; deleting again retries the cleanup.
func (w *workspace) deleteRecord(collection, id string) (storage.Data, error) {
	data, cleanupFailed, err := w.editCollection(true, collection, id, nil)
	if err == nil && cleanupFailed {
		err = errSecretKept
	}
	return data, err
}

var errSecretKept = i18n.Error("record deleted, but a saved key file or credential could not be removed")

func equalID(a, b *string) bool {
	return a == b || a != nil && b != nil && *a == *b
}

// editCollection saves (body) or removes (id) a record. cleanupFailed
// reports a saved credential of a deleted record, or of a host's old address,
// that could not be removed.
// The body is read by the caller, never while the store is locked.
func (w *workspace) editCollection(remove bool, collection, id string, body []byte) (data storage.Data, cleanupFailed bool, err error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, false, err
	}
	decode := func(dst any) error { return decodeJSON(body, dst) }
	secretID := id
	var moved string
	err = w.store.Update(func(data *storage.Data) error {
		if remove {
			data.DropReferences(id)
		}
		switch collection {
		case "hosts":
			var host storage.Host
			if !remove {
				if err := decode(&host); err != nil {
					return err
				}
				host.PasswordID = "" // never take a keyring reference from the editor
				id = host.ID
			}
			for i, old := range data.Hosts {
				if old.ID != id {
					continue
				}
				if remove {
					secretID = old.CredentialID()
					data.Hosts = slices.Delete(data.Hosts, i, i+1)
					return nil
				}
				host.PasswordID = old.PasswordID
				if !strings.EqualFold(old.Address, host.Address) || old.Port != host.Port ||
					old.Protocol != host.Protocol || old.Username != host.Username ||
					!equalID(old.IdentityID, host.IdentityID) {
					moved = old.CredentialID()
					host.PasswordID = storage.NewRecordID()
				}
				data.Hosts[i] = host
				return nil
			}
			if remove {
				return errors.New(i18n.T("record not found"))
			}
			data.Hosts = append(data.Hosts, host)
			return nil
		case "identities":
			return saveRecord(remove, id, decode, &data.Identities, func(v *storage.Identity) *string { return &v.ID })
		case "keys":
			return saveRecord(remove, id, decode, &data.Keys, func(v *storage.KeyEntry) *string { return &v.ID })
		case "snippets":
			return saveRecord(remove, id, decode, &data.Snippets, func(v *storage.Snippet) *string { return &v.ID })
		case "rules":
			return saveRecord(remove, id, decode, &data.Rules, func(v *storage.Rule) *string { return &v.ID })
		case "logs":
			if !remove {
				return errors.New(i18n.T("logs are generated by sessions"))
			}
			return saveRecord(remove, id, decode, &data.Logs, func(v *storage.LogEntry) *string { return &v.ID })
		case "settings":
			if remove {
				return errors.New(i18n.T("settings cannot be deleted"))
			}
			return decode(&data.Settings)
		case "known_hosts":
			if remove {
				return errors.New(i18n.T("submit the updated known hosts list"))
			}
			return decode(&data.KnownHosts)
		default:
			return errors.New(i18n.T("unknown data collection"))
		}
	})
	if err != nil {
		return storage.Data{}, false, err
	}
	// A saved password belongs to the destination it was typed for.
	if moved != "" {
		if err := credential.Set(moved, ""); err != nil {
			cleanupFailed = true
		}
	}
	if remove {
		switch collection {
		case "keys":
			if keyPath, err := w.store.KeyPath(id); err == nil {
				if err := os.Remove(keyPath); err != nil && !os.IsNotExist(err) {
					cleanupFailed = true
				}
			}
			fallthrough
		case "hosts", "identities":
			if err := credential.Set(secretID, ""); err != nil {
				// The profile deletion is already committed. Keep the saved snapshot usable.
				cleanupFailed = true
			}
		}
	}
	return w.store.Snapshot(), cleanupFailed, nil
}

// setHostGroup puts every host in chosen into group, in one save: either all
// of them move or none does.
func (w *workspace) setHostGroup(chosen map[string]bool, group string) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	if len(chosen) == 0 {
		return storage.Data{}, errors.New(i18n.T("Choose the hosts to put in the group"))
	}
	err := w.store.Update(func(data *storage.Data) error {
		moved := 0
		for i := range data.Hosts {
			if chosen[data.Hosts[i].ID] {
				data.Hosts[i].Group = group
				moved++
			}
		}
		if moved != len(chosen) {
			return errors.New(i18n.T("a chosen host was removed meanwhile"))
		}
		return nil
	})
	if err != nil {
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

// credentialID resolves the keyring entry for a saved host, identity or key.
func (w *workspace) credentialID(id string) (string, error) {
	if err := w.requireStore(); err != nil {
		return "", err
	}
	data := w.store.Snapshot()
	for _, item := range data.Hosts {
		if item.ID == id {
			return item.CredentialID(), nil
		}
	}
	for _, item := range data.Identities {
		if item.ID == id {
			return id, nil
		}
	}
	for _, item := range data.Keys {
		if item.ID == id {
			return id, nil
		}
	}
	return "", errors.New(i18n.T("record not found"))
}

// saveCredential saves the password or passphrase of a record, or removes
// it when secret is empty.
func (w *workspace) saveCredential(id, secret string) error {
	secretID, err := w.credentialID(id)
	if err != nil {
		return err
	}
	if len(secret) > 4096 {
		return errors.New(i18n.T("the secret exceeds 4 KiB"))
	}
	w.credentialVersion.Add(1)
	if err := credential.Set(secretID, secret); err != nil {
		return err
	}
	return nil
}

// importPrivateKey saves the private key file of a key record, and its public
// key in the record.
func (w *workspace) importPrivateKey(id string, raw []byte) error {
	if err := w.requireStore(); err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return errors.New(i18n.T("the private key exceeds 1 MiB"))
	}
	public, err := validatePrivateKey(raw)
	if err != nil {
		return err
	}
	return w.store.ReplaceKey(id, raw, public)
}

// Encrypted OpenSSH keys expose the public key before unlocking. Legacy
// encrypted PEM files need a passphrase before we can derive it.
func validatePrivateKey(raw []byte) (string, error) {
	signer, err := ssh.ParsePrivateKey(raw)
	if err == nil {
		return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey()))), nil
	}
	var locked *ssh.PassphraseMissingError
	if errors.As(err, &locked) {
		if locked.PublicKey != nil {
			return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(locked.PublicKey))), nil
		}
		block, _ := pem.Decode(raw)
		if block != nil && (block.Type == "RSA PRIVATE KEY" || block.Type == "EC PRIVATE KEY") && len(block.Bytes) > 0 && block.Headers["DEK-Info"] != "" {
			return "", nil
		}
	}
	return "", errors.New(i18n.T("invalid or unsupported private key. Use a PEM or OpenSSH key"))
}

// importKey creates a record directly from a public or private SSH key.
func (w *workspace) importKey(label string, raw []byte) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	label = strings.TrimSpace(label)
	if label == "" || len(label) > 512 {
		return storage.Data{}, errors.New(i18n.T("Enter a key label of at most 512 bytes"))
	}
	if len(raw) > 1<<20 {
		return storage.Data{}, errors.New(i18n.T("the key exceeds 1 MiB"))
	}
	entry := storage.KeyEntry{ID: storage.NewRecordID(), Label: label}
	public, comment, _, rest, err := ssh.ParseAuthorizedKey(raw)
	private := err != nil
	if private {
		entry.Public, err = validatePrivateKey(raw)
		if err != nil {
			return storage.Data{}, err
		}
	} else {
		if len(bytes.TrimSpace(rest)) != 0 {
			return storage.Data{}, errors.New(i18n.T("Import one public key at a time"))
		}
		entry.Public = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(public)))
		if comment != "" {
			entry.Public += " " + comment
		}
	}
	if parts := strings.Fields(entry.Public); len(parts) > 0 {
		entry.Kind = parts[0]
	}
	if private {
		if err := w.store.WriteKey(entry.ID, raw); err != nil {
			return storage.Data{}, err
		}
	}
	if err := w.store.Update(func(data *storage.Data) error {
		data.Keys = append(data.Keys, entry)
		return nil
	}); err != nil {
		if private {
			path, _ := w.store.KeyPath(entry.ID)
			_ = os.Remove(path)
		}
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

// generateKey makes a key pair, saves its private file and its record.
func (w *workspace) generateKey(label, algorithm string) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	if len(label) > 512 {
		return storage.Data{}, errors.New(i18n.T("Invalid key request"))
	}
	entry, private, err := generateKey(algorithm, label)
	defer clear(private)
	if err == nil {
		err = w.store.WriteKey(entry.ID, private)
		if err == nil {
			err = w.store.Update(func(data *storage.Data) error {
				data.Keys = append(data.Keys, entry)
				return nil
			})
			if err != nil {
				path, _ := w.store.KeyPath(entry.ID)
				_ = os.Remove(path)
			}
		}
	}
	if err != nil {
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

func (w *workspace) scanHostKeys(ctx context.Context, address string, port uint16) ([]scannedHostKey, error) {
	address = strings.Trim(address, "[]")
	if !validForwardHost(address) || len(address) > 253 {
		return nil, errors.New(i18n.T("Enter a direct SSH hostname or IP address"))
	}
	if port == 0 {
		port = 22
	}
	return w.discoverKeys(ctx, tr.Options{Host: address, Port: port})
}

// Only the intermediate hosts authenticate. Abort each target handshake
// after the signed host key arrives, before sending a username or credential.
func (w *workspace) discoverKeys(ctx context.Context, o tr.Options) ([]scannedHostKey, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	dial := (&net.Dialer{}).DialContext
	if n := len(o.Jumps); n > 0 {
		last := o.Jumps[n-1]
		last.Jumps = o.Jumps[:n-1]
		via, err := w.builtinBackend(nil, nil).Dial(ctx, last)
		if err != nil {
			return nil, err
		}
		defer via.Close()
		dial = via.DialContext
	}
	if o.Port == 0 {
		o.Port = 22
	}
	address := net.JoinHostPort(o.Host, strconv.Itoa(int(o.Port)))
	ctx, stop := context.WithTimeout(ctx, 8*time.Second)
	defer stop()
	var keys []scannedHostKey
	algorithms := slices.Clone(ssh.SupportedAlgorithms().HostKeys)
	for len(algorithms) > 0 {
		raw, err := dial(ctx, "tcp", address)
		if err != nil {
			return nil, err
		}
		closeConn := context.AfterFunc(ctx, func() { raw.Close() })
		var found ssh.PublicKey
		cfg := &ssh.ClientConfig{HostKeyAlgorithms: algorithms, HostKeyCallback: func(_ string, _ net.Addr, key ssh.PublicKey) error {
			found = key
			return errors.New("host key collected")
		}}
		_, _, _, err = ssh.NewClientConn(raw, address, cfg)
		closeConn()
		raw.Close()
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if found == nil {
			var mismatch *ssh.AlgorithmNegotiationError
			if len(keys) > 0 && errors.As(err, &mismatch) {
				break
			}
			return nil, fmt.Errorf(i18n.T("host key scan failed for %s: %w"), address, err)
		}
		keys = append(keys, scannedHostKey{storage.KnownHost{Host: o.Host, Port: o.Port, Key: strings.TrimSpace(string(ssh.MarshalAuthorizedKey(found)))}, ssh.FingerprintSHA256(found)})
		count := len(algorithms)
		algorithms = slices.DeleteFunc(algorithms, func(a string) bool {
			return a == found.Type() || found.Type() == ssh.KeyAlgoRSA && strings.HasPrefix(a, "rsa-sha2-")
		})
		if len(algorithms) == count {
			break
		}
	}
	return keys, nil
}

// Imports.

// importSSHConfig adds the hosts of an SSH config. partial names those
// that lost settings KaliumTerm does not import.
func (w *workspace) importSSHConfig(config string) (count int, partial []string, err error) {
	if err := w.requireStore(); err != nil {
		return 0, nil, err
	}
	if len(config) > 1<<20 {
		return 0, nil, errors.New(i18n.T("the SSH config exceeds 1 MiB"))
	}
	// ssh reads the user's own config again as it connects, by the alias.
	own := false
	if home, err := os.UserHomeDir(); err == nil {
		mine, err := os.ReadFile(filepath.Join(home, ".ssh", "config"))
		own = err == nil && strings.TrimSpace(strings.ReplaceAll(string(mine), "\r\n", "\n")) == strings.TrimSpace(strings.ReplaceAll(config, "\r\n", "\n"))
	}
	return w.store.ImportSSHConfig(config, own)
}

func (w *workspace) importPuTTY() (int, error) {
	if err := w.requireStore(); err != nil {
		return 0, err
	}
	count, err := putty.Import(w.store)
	if err != nil {
		return 0, err
	}
	return count, nil
}

// importTermius imports a Termius export, or the installed app's data when
// path is blank. With an error, count is what was imported without the keys
// the error names.
func (w *workspace) importTermius(path string, includeSecrets bool) (int, error) {
	if err := w.requireStore(); err != nil {
		return 0, err
	}
	if strings.TrimSpace(path) == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return 0, errors.New(i18n.T("Enter the path to a Termius export or IndexedDB folder"))
		}
		path = filepath.Join(dir, "Termius", "IndexedDB", "file__0.indexeddb.leveldb")
	}
	return termius.Import(w.store, path, includeSecrets)
}

// Remote files.

// fileTarget is the SSH host of a file transfer: a saved host, or a
// destination and port.
type fileTarget struct {
	SessionID   string // exact originating connection, unique across reconnects
	Host        string
	Destination string
	Port        uint16
	FTP         string // "" for SFTP, else one of the FTP modes
}

func (w *workspace) prepareFileTarget(target fileTarget) (sessionOptions, error) {
	if w.store != nil && target.Host != "" {
		if host, ok := w.store.Host(target.Host); ok && host.Protocol == storage.Protocol5250 {
			return w.midrangeSSH(host)
		}
	}
	options := sessionOptions{HostID: target.Host, Destination: target.Destination, Protocol: "ssh", Port: target.Port}
	if err := w.prepareSession(&options); err != nil || options.Protocol != "ssh" {
		if err == nil {
			err = errors.New(i18n.T("file transfers require SSH"))
		}
		return sessionOptions{}, err
	}
	if options.Destination == "" {
		return sessionOptions{}, errors.New(i18n.T("Enter an SSH host for file transfer"))
	}
	return options, nil
}

func validRemotePath(remote string) bool {
	return remote != "" && !strings.ContainsRune(remote, 0) && len(remote) <= 4096
}

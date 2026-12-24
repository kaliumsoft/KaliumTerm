package native

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"time"

	"kyroterm/console"
	"kyroterm/credential"
	"kyroterm/putty"
	"kyroterm/storage"
	"kyroterm/termius"
)

var (
	errSessionNotFound    = errors.New("session not found")
	errSelectFile         = errors.New("select a file to download")
	errInvalidDestination = errors.New("invalid destination path")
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
		return fmt.Errorf("expected a single JSON value")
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
	return w.openSession(w.ctx, request, false)
}

// openSession starts a session. replacing is a reconnect, whose ended
// session leaves the limit once the new one is shown.
func (w *workspace) openSession(ctx context.Context, request sessionOptions, replacing bool) (sessionInfo, error) {
	if err := ctx.Err(); err != nil {
		return sessionInfo{}, err
	}
	prepared := request
	if err := w.prepareSession(&prepared); err != nil {
		return sessionInfo{}, err
	}
	return w.create(ctx, prepared, request, replacing)
}

// writeInput sends data to the session's program. Windows shells without a
// pseudo-console read CRLF line endings.
func (s *session) writeInput(data []byte) error {
	if runtime.GOOS == "windows" && s.local && !s.info.Interactive {
		data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		data = []byte(strings.ReplaceAll(string(data), "\n", "\r\n"))
	}
	s.inputMu.Lock()
	var err error
	if !s.noteInput(data) {
		_, err = s.input.Write(data)
	}
	s.inputMu.Unlock()
	if err != nil {
		return fmt.Errorf("Session input is closed")
	}
	return nil
}

func (s *session) resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return fmt.Errorf("Invalid terminal dimensions")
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
func (w *workspace) reconnectSession(ctx context.Context, id string) (sessionInfo, error) {
	previous := w.lookup(id)
	if previous == nil {
		return sessionInfo{}, errSessionNotFound
	}
	previous.mu.Lock()
	closed := previous.closed
	previous.mu.Unlock()
	if !closed {
		return sessionInfo{}, fmt.Errorf("Session is still running")
	}
	return w.openSession(ctx, previous.reconnect, true)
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
		return fmt.Errorf("saved profiles are unavailable")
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

var errPasswordKept = errors.New("host saved, but the password saved for its old address could not be removed and may be sent to the new one: remove it with Password")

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

var errSecretKept = errors.New("record deleted, but a saved key file or credential could not be removed")

// editCollection saves (body) or removes (id) a record. cleanupFailed
// reports a saved credential of a deleted record, or of a host's old address,
// that could not be removed.
// The body is read by the caller, never while the store is locked.
func (w *workspace) editCollection(remove bool, collection, id string, body []byte) (data storage.Data, cleanupFailed bool, err error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, false, err
	}
	decode := func(dst any) error { return decodeJSON(body, dst) }
	var moved []string // hosts that now connect elsewhere
	err = w.store.Update(func(data *storage.Data) error {
		moved = nil
		before := slices.Clone(data.Hosts)
		defer func() {
			if remove || collection != "hosts" {
				return
			}
			for _, h := range data.Hosts {
				if i := slices.IndexFunc(before, func(o storage.Host) bool { return o.ID == h.ID }); i >= 0 &&
					(!strings.EqualFold(before[i].Address, h.Address) || before[i].Port != h.Port || before[i].Protocol != h.Protocol) {
					moved = append(moved, h.ID)
				}
			}
		}()
		if remove {
			data.DropReferences(id)
		}
		switch collection {
		case "hosts":
			return saveRecord(remove, id, decode, &data.Hosts, func(v *storage.Host) *string { return &v.ID })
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
				return fmt.Errorf("logs are generated by sessions")
			}
			return saveRecord(remove, id, decode, &data.Logs, func(v *storage.LogEntry) *string { return &v.ID })
		case "settings":
			if remove {
				return fmt.Errorf("settings cannot be deleted")
			}
			return decode(&data.Settings)
		case "known_hosts":
			if remove {
				return fmt.Errorf("submit the updated known hosts list")
			}
			return decode(&data.KnownHosts)
		default:
			return fmt.Errorf("unknown data collection")
		}
	})
	if err != nil {
		return storage.Data{}, false, err
	}
	// A saved password belongs to the destination it was typed for.
	for _, id := range moved {
		if err := credential.Set(id, ""); err != nil {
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
			if err := credential.Set(id, ""); err != nil {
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
		return storage.Data{}, fmt.Errorf("Choose the hosts to put in the group")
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
			return fmt.Errorf("a chosen host was removed meanwhile")
		}
		return nil
	})
	if err != nil {
		return storage.Data{}, err
	}
	return w.store.Snapshot(), nil
}

// authorizeCredential reports whether id names a saved host, identity or
// key, the only records with secrets.
func (w *workspace) authorizeCredential(id string) error {
	if err := w.requireStore(); err != nil {
		return err
	}
	data := w.store.Snapshot()
	for _, item := range data.Hosts {
		if item.ID == id {
			return nil
		}
	}
	for _, item := range data.Identities {
		if item.ID == id {
			return nil
		}
	}
	for _, item := range data.Keys {
		if item.ID == id {
			return nil
		}
	}
	return fmt.Errorf("record not found")
}

// saveCredential saves the password or passphrase of a record, or removes
// it when secret is empty.
func (w *workspace) saveCredential(id, secret string) error {
	if err := w.authorizeCredential(id); err != nil {
		return err
	}
	if len(secret) > 4096 {
		return fmt.Errorf("the secret exceeds 4 KiB")
	}
	w.credentialVersion.Add(1)
	if err := credential.Set(id, secret); err != nil {
		return err
	}
	return nil
}

func (w *workspace) findKey(id string) error {
	if err := w.requireStore(); err != nil {
		return err
	}
	for _, key := range w.store.Snapshot().Keys {
		if key.ID == id {
			return nil
		}
	}
	return fmt.Errorf("key not found")
}

// importPrivateKey saves the private key file of a key record, and its public
// key in the record.
func (w *workspace) importPrivateKey(id string, raw []byte) error {
	if err := w.findKey(id); err != nil {
		return err
	}
	if len(raw) > 1<<20 {
		return fmt.Errorf("the private key exceeds 1 MiB")
	}
	public, err := validatePrivateKey(raw)
	if err != nil {
		return err
	}
	path, err := w.store.KeyPath(id)
	if err != nil {
		return err
	}
	_, statErr := os.Stat(path)
	if err := w.store.WriteKey(id, raw); err != nil {
		return err
	}
	if public == "" && statErr != nil {
		return nil // a first private key: the public key typed in the record may be its own
	}
	return w.store.Update(func(data *storage.Data) error {
		for i := range data.Keys {
			if key := &data.Keys[i]; key.ID == id {
				key.Kind, _, _ = strings.Cut(public, " ")
				key.Kind, key.Public = cmp.Or(key.Kind, "Locked key"), public
			}
		}
		return nil
	})
}

// validatePrivateKey has the system OpenSSH read the whole key and derive its
// public half, which it returns. An encrypted key is accepted, because OpenSSH can read it but not decrypt it: its passphrase is not known here.
// The public key is then blank unless the file has it in the clear.
func validatePrivateKey(raw []byte) (public string, err error) {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return "", errors.New("OpenSSH ssh-keygen is required to check the private key")
	}
	dir, err := os.MkdirTemp("", "kyroterm-key-*")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "key")
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := console.HideWindow(exec.CommandContext(ctx, keygen, "-y", "-P", "", "-f", path)).CombinedOutput()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	if !strings.Contains(string(out), "incorrect passphrase supplied") {
		return "", errors.New("not a valid PEM or OpenSSH private key")
	}
	if block, _ := pem.Decode(raw); block != nil {
		key, _ := putty.DecodeExistingOpenSSHKey(raw, block.Bytes)
		public = key.Public
	}
	return public, nil
}

// generateKey makes a key pair, saves its private file and its record.
func (w *workspace) generateKey(label, algorithm string) (storage.Data, error) {
	if err := w.requireStore(); err != nil {
		return storage.Data{}, err
	}
	if len(label) > 512 {
		return storage.Data{}, fmt.Errorf("Invalid key request")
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

// scanHostKeys asks a host for its SSH public keys with ssh-keyscan.
func (w *workspace) scanHostKeys(ctx context.Context, address string, port uint16) ([]scannedHostKey, error) {
	address = strings.Trim(address, "[]")
	if !validForwardHost(address) || len(address) > 253 {
		return nil, fmt.Errorf("Enter a direct SSH hostname or IP address")
	}
	if port == 0 {
		port = 22
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := console.HideWindow(exec.CommandContext(ctx, "ssh-keyscan", "-T", "5", "-p", strconv.Itoa(int(port)), address)).Output()
	keys := parseHostKeys(address, port, string(output))
	if len(keys) == 0 {
		if ctx.Err() == nil {
			keys = recoverHostKey(ctx, address, port)
			if len(keys) != 0 {
				return keys, nil
			}
		}
		if err == nil {
			err = fmt.Errorf("no SSH public keys returned")
		}
		return nil, fmt.Errorf("Host key scan failed: %s", err.Error())
	}
	return keys, nil
}

// Imports.

// importSSHConfig adds the hosts of an SSH config. partial names those
// that lost settings KyroTerm does not import.
func (w *workspace) importSSHConfig(config string) (count int, partial []string, err error) {
	if err := w.requireStore(); err != nil {
		return 0, nil, err
	}
	if len(config) > 1<<20 {
		return 0, nil, fmt.Errorf("the SSH config exceeds 1 MiB")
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
			return 0, fmt.Errorf("Enter the path to a Termius export or IndexedDB folder")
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
}

func (w *workspace) prepareFileTarget(target fileTarget) (sessionOptions, error) {
	options := sessionOptions{HostID: target.Host, Destination: target.Destination, Protocol: "ssh", Port: target.Port}
	if err := w.prepareSession(&options); err != nil || options.Protocol != "ssh" {
		if err == nil {
			err = fmt.Errorf("file transfers require SSH")
		}
		return sessionOptions{}, err
	}
	if options.Destination == "" {
		return sessionOptions{}, fmt.Errorf("Enter an SSH host for file transfer")
	}
	return options, nil
}

func validRemotePath(remote string) bool {
	return remote != "" && !strings.ContainsRune(remote, 0) && len(remote) <= 4096
}

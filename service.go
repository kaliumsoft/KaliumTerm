package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

// serviceError is a failure of a workspace operation with a status that
// says what kind it is; the UI shows only its message.
type serviceError struct {
	status int
	err    error
}

func (e *serviceError) Error() string { return e.err.Error() }
func (e *serviceError) Unwrap() error { return e.err }

func failure(status int, err error) error { return &serviceError{status: status, err: err} }

func failuref(status int, format string, args ...any) error {
	return failure(status, fmt.Errorf(format, args...))
}

var (
	errSessionNotFound    = failuref(http.StatusNotFound, "session not found")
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

func (w *workspace) listSessions() []sessionInfo {
	w.mu.Lock()
	defer w.mu.Unlock()
	sessions := make([]sessionInfo, 0, len(w.sessions))
	for _, s := range w.sessions {
		sessions = append(sessions, s.info)
	}
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].ID < sessions[j].ID })
	return sessions
}

// createSession validates and resolves request, then starts its session.
func (w *workspace) createSession(request sessionOptions) (sessionInfo, error) {
	return w.openSession(request, false)
}

// openSession starts a session. replacing is a reconnect, whose ended
// session leaves the limit once the new one is shown.
func (w *workspace) openSession(request sessionOptions, replacing bool) (sessionInfo, error) {
	prepared := request
	if err := w.prepareSession(&prepared); err != nil {
		return sessionInfo{}, failure(http.StatusBadRequest, err)
	}
	info, err := w.create(prepared, request, replacing)
	if err != nil {
		return sessionInfo{}, failure(http.StatusServiceUnavailable, err)
	}
	return info, nil
}

// writeInput sends data to the session's program. Windows shells without a
// pseudo-console read CRLF line endings.
func (s *session) writeInput(data []byte) error {
	if runtime.GOOS == "windows" && s.local && !s.info.Interactive {
		data = []byte(strings.ReplaceAll(string(data), "\r\n", "\n"))
		data = []byte(strings.ReplaceAll(string(data), "\n", "\r\n"))
	}
	s.inputMu.Lock()
	_, err := s.input.Write(data)
	s.inputMu.Unlock()
	if err != nil {
		return failuref(http.StatusConflict, "Session input is closed")
	}
	return nil
}

func (s *session) resize(rows, cols uint16) error {
	if rows == 0 || cols == 0 {
		return failuref(http.StatusBadRequest, "Invalid terminal dimensions")
	}
	if target, ok := s.input.(interface{ Resize(uint16, uint16) error }); ok {
		if err := target.Resize(rows, cols); err != nil {
			return failure(http.StatusConflict, err)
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
func (w *workspace) reconnectSession(id string) (sessionInfo, error) {
	previous := w.lookup(id)
	if previous == nil {
		return sessionInfo{}, errSessionNotFound
	}
	previous.mu.Lock()
	closed := previous.closed
	previous.mu.Unlock()
	if !closed {
		return sessionInfo{}, failuref(http.StatusConflict, "Session is still running")
	}
	return w.openSession(previous.reconnect, true)
}

// Saved data.

func (w *workspace) snapshot() Data {
	if w.store == nil {
		return defaultData()
	}
	return w.store.Snapshot()
}

func (w *workspace) requireStore() error {
	if w.store == nil {
		return failuref(http.StatusServiceUnavailable, "saved profiles are unavailable")
	}
	return nil
}

// saveCollection adds or replaces a record of collection from its JSON, or
// replaces the settings or the known hosts list, and returns the saved data.
func (w *workspace) saveCollection(collection string, raw []byte) (Data, error) {
	data, _, err := w.editCollection(http.MethodPost, collection, "", raw)
	return data, err
}

// deleteRecord deletes a record and the secrets saved for it.
// When the record is gone but a secret remains, it returns the new data
// with errSecretKept; deleting again retries the cleanup.
func (w *workspace) deleteRecord(collection, id string) (Data, error) {
	data, cleanupFailed, err := w.editCollection(http.MethodDelete, collection, id, nil)
	if err == nil && cleanupFailed {
		err = errSecretKept
	}
	return data, err
}

var errSecretKept = errors.New("record deleted, but a saved key file or credential could not be removed")

// editCollection posts (body) or deletes (id) a record. cleanupFailed
// reports a deleted record whose saved credential could not be removed.
// The body is read by the caller, never while the store is locked.
func (w *workspace) editCollection(method, collection, id string, body []byte) (data Data, cleanupFailed bool, err error) {
	if err := w.requireStore(); err != nil {
		return Data{}, false, err
	}
	decode := func(dst any) error { return decodeJSON(body, dst) }
	var moved []string // hosts that now connect elsewhere
	err = w.store.Update(func(data *Data) error {
		moved = nil
		before := slices.Clone(data.Hosts)
		defer func() {
			if method != http.MethodPost || collection != "hosts" {
				return
			}
			for _, h := range data.Hosts {
				if i := slices.IndexFunc(before, func(o Host) bool { return o.ID == h.ID }); i >= 0 &&
					(!strings.EqualFold(before[i].Address, h.Address) || before[i].Port != h.Port || before[i].Protocol != h.Protocol) {
					moved = append(moved, h.ID)
				}
			}
		}()
		if method == http.MethodDelete {
			data.dropReferences(id)
		}
		switch collection {
		case "hosts":
			return saveRecord(method, id, decode, &data.Hosts, func(v *Host) *string { return &v.ID })
		case "identities":
			return saveRecord(method, id, decode, &data.Identities, func(v *Identity) *string { return &v.ID })
		case "keys":
			return saveRecord(method, id, decode, &data.Keys, func(v *KeyEntry) *string { return &v.ID })
		case "snippets":
			return saveRecord(method, id, decode, &data.Snippets, func(v *Snippet) *string { return &v.ID })
		case "rules":
			return saveRecord(method, id, decode, &data.Rules, func(v *Rule) *string { return &v.ID })
		case "logs":
			if method != http.MethodDelete {
				return fmt.Errorf("logs are generated by sessions")
			}
			return saveRecord(method, id, decode, &data.Logs, func(v *LogEntry) *string { return &v.ID })
		case "settings":
			if method != http.MethodPost {
				return fmt.Errorf("settings cannot be deleted")
			}
			return decode(&data.Settings)
		case "known_hosts":
			if method != http.MethodPost {
				return fmt.Errorf("submit the updated known hosts list")
			}
			return decode(&data.KnownHosts)
		default:
			return fmt.Errorf("unknown data collection")
		}
	})
	if err != nil {
		return Data{}, false, failure(http.StatusBadRequest, err)
	}
	// A saved password belongs to the destination it was typed for.
	for _, id := range moved {
		if err := setCredential(id, ""); err != nil {
			cleanupFailed = true
		}
	}
	if method == http.MethodDelete {
		switch collection {
		case "keys":
			if keyPath, err := w.store.KeyPath(id); err == nil {
				if err := os.Remove(keyPath); err != nil && !os.IsNotExist(err) {
					cleanupFailed = true
				}
			}
			fallthrough
		case "hosts", "identities":
			if err := setCredential(id, ""); err != nil {
				// The profile deletion is already committed. Keep the saved snapshot usable.
				cleanupFailed = true
			}
		}
	}
	return w.store.Snapshot(), cleanupFailed, nil
}

// setHostGroup puts every host in chosen into group, in one save: either all
// of them move or none does.
func (w *workspace) setHostGroup(chosen map[string]bool, group string) (Data, error) {
	if err := w.requireStore(); err != nil {
		return Data{}, err
	}
	if len(chosen) == 0 {
		return Data{}, failuref(http.StatusBadRequest, "Choose the hosts to put in the group")
	}
	err := w.store.Update(func(data *Data) error {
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
		return Data{}, failure(http.StatusBadRequest, err)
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
	return failuref(http.StatusNotFound, "record not found")
}

// saveCredential saves the password or passphrase of a record, or removes
// it when secret is empty.
func (w *workspace) saveCredential(id, secret string) error {
	if err := w.authorizeCredential(id); err != nil {
		return err
	}
	if len(secret) > 4096 {
		return failuref(http.StatusBadRequest, "the secret exceeds 4 KiB")
	}
	if err := setCredential(id, secret); err != nil {
		return failure(http.StatusBadRequest, err)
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
	return failuref(http.StatusNotFound, "key not found")
}

// importPrivateKey saves the private key file of a key record.
func (w *workspace) importPrivateKey(id string, pem []byte) error {
	if err := w.findKey(id); err != nil {
		return err
	}
	var err error
	if len(pem) > 1<<20 {
		err = fmt.Errorf("the private key exceeds 1 MiB")
	} else {
		err = validatePrivateKey(pem)
	}
	if err == nil {
		err = w.store.WriteKey(id, pem)
	}
	if err != nil {
		return failure(http.StatusBadRequest, err)
	}
	return nil
}

// validatePrivateKey has the system OpenSSH read the whole key and derive its
// public half. An encrypted key is accepted: its passphrase is not known here.
func validatePrivateKey(pem []byte) error {
	keygen, err := exec.LookPath("ssh-keygen")
	if err != nil {
		return errors.New("OpenSSH ssh-keygen is required to check the private key")
	}
	dir, err := os.MkdirTemp("", "kyroterm-key-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "key")
	if err := os.WriteFile(path, pem, 0o600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, keygen, "-y", "-P", "", "-f", path).CombinedOutput()
	if err != nil && !strings.Contains(string(out), "passphrase") {
		return errors.New("not a valid PEM or OpenSSH private key")
	}
	return nil
}

// generateKey makes a key pair, saves its private file and its record.
func (w *workspace) generateKey(label, algorithm string) (Data, error) {
	if err := w.requireStore(); err != nil {
		return Data{}, err
	}
	if len(label) > 512 {
		return Data{}, failuref(http.StatusBadRequest, "Invalid key request")
	}
	entry, private, err := generateKey(algorithm, label)
	defer clear(private)
	if err == nil {
		err = w.store.WriteKey(entry.ID, private)
		if err == nil {
			err = w.store.Update(func(data *Data) error {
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
		return Data{}, failure(http.StatusBadRequest, err)
	}
	return w.store.Snapshot(), nil
}

// scanHostKeys asks a host for its SSH public keys with ssh-keyscan.
func (w *workspace) scanHostKeys(ctx context.Context, address string, port uint16) ([]scannedHostKey, error) {
	address = strings.Trim(address, "[]")
	if !validForwardHost(address) || len(address) > 253 {
		return nil, failuref(http.StatusBadRequest, "Enter a direct SSH hostname or IP address")
	}
	if port == 0 {
		port = 22
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	output, err := hideConsoleWindow(exec.CommandContext(ctx, "ssh-keyscan", "-T", "5", "-p", strconv.Itoa(int(port)), address)).Output()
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
		return nil, failuref(http.StatusBadGateway, "Host key scan failed: %s", err.Error())
	}
	return keys, nil
}

// Imports.

func (w *workspace) importSSHConfig(config string) (int, error) {
	if err := w.requireStore(); err != nil {
		return 0, err
	}
	if len(config) > 1<<20 {
		return 0, failuref(http.StatusBadRequest, "the SSH config exceeds 1 MiB")
	}
	count, err := w.store.ImportSSHConfig(config)
	if err != nil {
		return 0, failure(http.StatusBadRequest, err)
	}
	return count, nil
}

func (w *workspace) importPuTTY() (int, error) {
	if err := w.requireStore(); err != nil {
		return 0, err
	}
	count, err := importPutty(w.store)
	if err != nil {
		return 0, failure(http.StatusBadRequest, err)
	}
	return count, nil
}

// importTermius imports a Termius export, or the installed app's data when
// path is blank.
func (w *workspace) importTermius(path string, includeSecrets bool) (int, error) {
	if err := w.requireStore(); err != nil {
		return 0, err
	}
	if strings.TrimSpace(path) == "" {
		dir, err := os.UserConfigDir()
		if err != nil {
			return 0, failuref(http.StatusBadRequest, "Enter the path to a Termius export or IndexedDB folder")
		}
		path = filepath.Join(dir, "Termius", "IndexedDB", "file__0.indexeddb.leveldb")
	}
	count, err := importTermius(w.store, path, includeSecrets)
	if err != nil {
		return 0, failure(http.StatusBadRequest, err)
	}
	return count, nil
}

// Remote files.

// fileTarget is the SSH host of a file transfer: a saved host, or a
// destination and port.
type fileTarget struct {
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
		return sessionOptions{}, failure(http.StatusBadRequest, err)
	}
	if options.Destination == "" {
		return sessionOptions{}, failuref(http.StatusBadRequest, "Enter an SSH host for file transfer")
	}
	return options, nil
}

func validRemotePath(remote string) bool {
	return remote != "" && !strings.ContainsRune(remote, 0) && len(remote) <= 4096
}

// withSFTP runs fn with an SFTP client over the system's ssh, which ends as
// fn returns.
const sftpIdleTimeout = 2 * time.Minute

func (w *workspace) withSFTP(ctx context.Context, options sessionOptions, fn func(*sftpClient) error) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	// The transfer ends when the server answers nothing for sftpIdleTimeout.
	idle := time.AfterFunc(sftpIdleTimeout, cancel)
	defer idle.Stop()
	batch := "yes"
	if options.credentials != [3]string{} {
		batch = "no"
	}
	args := []string{"-T", "-s", "-o", "BatchMode=" + batch, "-o", "StrictHostKeyChecking=yes", "-o", "ClearAllForwardings=yes", "-o", "ConnectTimeout=10"}
	args = append(append(args, options.sshArgs...), "--", options.Destination, "sftp")
	cmd, cleanup, err := processCommand(ctx, "ssh", args, options)
	if err != nil {
		return failure(http.StatusBadGateway, err)
	}
	defer cleanup()
	input, err := cmd.StdinPipe()
	if err != nil {
		return failure(http.StatusBadGateway, err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		return failure(http.StatusBadGateway, err)
	}
	if err := cmd.Start(); err != nil {
		return failure(http.StatusBadGateway, err)
	}
	defer func() {
		_ = input.Close()
		cancel()
		_ = cmd.Wait()
	}()
	client, err := newSFTPClient(sftpWire{output, input})
	if err != nil {
		return failuref(http.StatusBadGateway, "Could not open the SSH file subsystem: %s", err.Error())
	}
	client.onProgress = func() { idle.Reset(sftpIdleTimeout) }
	if err := fn(client); err != nil {
		return failure(http.StatusBadGateway, err)
	}
	return nil
}

// fileOperation prepares target, checks remote and runs fn over SFTP.
func (w *workspace) fileOperation(ctx context.Context, target fileTarget, remote string, fn func(*sftpClient) error) error {
	options, err := w.prepareFileTarget(target)
	if err != nil {
		return err
	}
	if !validRemotePath(remote) {
		return failuref(http.StatusBadRequest, "Invalid remote path")
	}
	return w.withSFTP(ctx, options, fn)
}

// listFiles resolves remote ("." when empty) and lists the folder.
func (w *workspace) listFiles(ctx context.Context, target fileTarget, remote string) (string, []sftpEntry, error) {
	if remote == "" {
		remote = "."
	}
	var current string
	var entries []sftpEntry
	err := w.fileOperation(ctx, target, remote, func(client *sftpClient) error {
		var err error
		if current, err = client.RealPath(remote); err != nil {
			return err
		}
		entries, err = client.List(current)
		return err
	})
	return current, entries, err
}

func (w *workspace) downloadFile(ctx context.Context, target fileTarget, remote string, dst io.Writer) error {
	return w.fileOperation(ctx, target, remote, func(client *sftpClient) error {
		entry, err := client.Stat(remote)
		if err != nil {
			return err
		}
		if entry.IsDir {
			return errSelectFile
		}
		return client.Download(remote, dst)
	})
}

func (w *workspace) uploadFile(ctx context.Context, target fileTarget, remote string, src io.Reader) error {
	return w.fileOperation(ctx, target, remote, func(client *sftpClient) error { return client.Upload(remote, src) })
}

func (w *workspace) makeDirectory(ctx context.Context, target fileTarget, remote string) error {
	return w.fileOperation(ctx, target, remote, func(client *sftpClient) error { return client.Mkdir(remote) })
}

func (w *workspace) removeFile(ctx context.Context, target fileTarget, remote string, directory bool) error {
	return w.fileOperation(ctx, target, remote, func(client *sftpClient) error { return client.Remove(remote, directory) })
}

func (w *workspace) renameFile(ctx context.Context, target fileTarget, remote, next string) error {
	return w.fileOperation(ctx, target, remote, func(client *sftpClient) error {
		if !validRemotePath(next) {
			return errInvalidDestination
		}
		return client.Rename(remote, next)
	})
}

package storage

import (
	"bytes"
	"cmp"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"kaliumterm/i18n"
	"kaliumterm/privatefile"
)

const (
	ProtocolSSH       = "Ssh"
	ProtocolTelnet    = "Telnet"
	Protocol3270      = "3270"
	Protocol5250      = "5250"
	ProtocolSerial    = "Serial"
	ProtocolLocal     = "Local"
	DefaultSSHPort    = 22
	DefaultTelnetPort = 23
	Default3270Port   = 992
	Default5250Port   = 992
	MaxSessionLogs    = 500
)

type SerialOptions struct {
	Path     string `json:"path"`
	Baud     uint32 `json:"baud"`
	DataBits uint8  `json:"data_bits"`
	StopBits uint8  `json:"stop_bits"`
	Parity   string `json:"parity"`
	Flow     string `json:"flow"`
	Latin1   bool   `json:"latin1"`
}

func DefaultSerialOptions() SerialOptions {
	return SerialOptions{Baud: 9600, DataBits: 8, StopBits: 1, Parity: "None", Flow: "None"}
}

func (s *SerialOptions) UnmarshalJSON(raw []byte) error {
	type fields SerialOptions
	options := fields(DefaultSerialOptions())
	if err := json.Unmarshal(raw, &options); err != nil {
		return err
	}
	*s = SerialOptions(options)
	return nil
}

type Host struct {
	ForwardID        string  `json:"forward_id,omitempty"`
	PasswordID       string  `json:"password_id,omitempty"` // empty uses the original host ID
	SSHAgent         bool    `json:"ssh_agent,omitempty"`
	SSHEngine        string  `json:"ssh_engine,omitempty"`
	ID               string  `json:"id"`
	Protocol         string  `json:"protocol"`
	TermType         string  `json:"term_type"`
	Latin1           bool    `json:"latin1"`
	SkipCloseConfirm bool    `json:"skip_close_confirm"`
	Label            string  `json:"label"`
	Address          string  `json:"address"`
	Port             uint16  `json:"port"`
	StartTLS         bool    `json:"start_tls,omitempty"`
	Username         string  `json:"username"`
	Group            string  `json:"group"`
	Tags             string  `json:"tags"`
	KeyID            *string `json:"key_id"`
	IdentityID       *string `json:"identity_id"`
	JumpID           *string `json:"jump_id"`
	StartupSnippet   *string `json:"startup_snippet"`
	// Baud is a Serial host's rate; its Address is the device.
	Baud uint32 `json:"baud,omitempty"`
	// Shell is the program a Local host runs; empty for the system's.
	Shell string `json:"shell,omitempty"`
	// DownloadFolder is where an SSH host's files download to; "" is the
	// folder of the settings.
	DownloadFolder string `json:"download_folder,omitempty"`
	// The rest are a TN3270 host's options; zero values are the defaults. A
	// TN5250 host shares Model, CodePage, LUNames (one device name, the
	// first of a list), TLSMin, TLSInsecure and PrinterFile.
	Model    string `json:"model,omitempty"`
	CodePage string `json:"code_page,omitempty"`
	// LUNames are comma-separated, tried in order.
	LUNames string `json:"lu_names,omitempty"`
	// TN3270TermType is apart from TermType, which may hold an xterm type.
	TN3270TermType string `json:"tn3270_term_type,omitempty"`
	Typeahead      bool   `json:"typeahead,omitempty"`
	NullSpace      bool   `json:"null_space,omitempty"`
	DisableTN3270E bool   `json:"disable_tn3270e,omitempty"`
	// TLSMin is the oldest TLS version accepted: "" is 1.2, or "1.1" or "1.0"
	// for hosts that offer nothing newer.
	TLSMin string `json:"tls_min,omitempty"`
	// TLSInsecure accepts any certificate, for this host only.
	TLSInsecure bool `json:"tls_insecure,omitempty"`
	// A TN5250 host's file access: the ports, 0 for SFTP's 22 and FTP's 21
	// (990 for implicit TLS), and the FTP security, "" for explicit TLS.
	SSHPort     uint16 `json:"ssh_port,omitempty"`
	FTPPort     uint16 `json:"ftp_port,omitempty"`
	FTPSecurity string `json:"ftp_security,omitempty"`
	// Enhanced offers a TN5250 host the graphical interface: windows,
	// selection fields and scroll bars.
	Enhanced bool `json:"enhanced,omitempty"`
	// Macro names the 5250 macro played on connecting.
	Macro string `json:"macro,omitempty"`
	// A TN5250 printer's host print transform type and model, such as
	// "*HPII" (empty prints text), and IBMFONT value.
	PrinterTransform string `json:"printer_transform,omitempty"`
	PrinterFont      string `json:"printer_font,omitempty"`
	// AutoSignOn signs a TN5250 host on with its user name and saved password.
	// PasswordLevel is the host's QPWDLVL as the editor words it, "" for 2 or 3.
	AutoSignOn    bool   `json:"auto_signon,omitempty"`
	PasswordLevel string `json:"password_level,omitempty"`
	SignOnProgram string `json:"signon_program,omitempty"`
	SignOnMenu    string `json:"signon_menu,omitempty"`
	SignOnLibrary string `json:"signon_library,omitempty"`
	// PrinterFile makes the host a printer (3287, or 5250) that appends to this file.
	PrinterFile      string `json:"printer_file,omitempty"`
	PrinterAssociate bool   `json:"printer_associate,omitempty"`
}

func (h *Host) UnmarshalJSON(raw []byte) error {
	type fields Host
	host := fields{Protocol: ProtocolSSH, Port: DefaultSSHPort}
	if err := json.Unmarshal(raw, &host); err != nil {
		return err
	}
	if host.SSHEngine != "" && host.SSHEngine != "openssh" && host.SSHEngine != "builtin" {
		return fmt.Errorf(i18n.T("unknown SSH engine %q. Choose openssh or builtin"), host.SSHEngine)
	}
	if host.ID == "" {
		host.ID = NewRecordID()
	}
	*h = Host(host)
	return nil
}

func (h Host) CredentialID() string { return cmp.Or(h.PasswordID, h.ID) }

func (h Host) Title() string {
	if h.Label != "" {
		return h.Label
	}
	if h.Protocol == ProtocolLocal {
		return cmp.Or(h.Shell, "Local shell")
	}
	return h.Address
}

type Identity struct {
	ID       string  `json:"id"`
	Label    string  `json:"label"`
	Username string  `json:"username"`
	KeyID    *string `json:"key_id"`
}

type KeyEntry struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	Kind   string `json:"kind"`
	Public string `json:"public"`
}

type Snippet struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Script  string `json:"script"`
	Package string `json:"package"`
}

type Rule struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Kind        string `json:"kind"`
	HostID      string `json:"host_id"`
	BindAddress string `json:"bind_address"`
	BindPort    uint16 `json:"bind_port"`
	DestHost    string `json:"dest_host"`
	DestPort    uint16 `json:"dest_port"`
}

func (r *Rule) UnmarshalJSON(raw []byte) error {
	type fields Rule
	rule := fields{Kind: "Local", BindAddress: "127.0.0.1", BindPort: 8080, DestHost: "localhost", DestPort: 80}
	if err := json.Unmarshal(raw, &rule); err != nil {
		return err
	}
	if rule.ID == "" {
		rule.ID = NewRecordID()
	}
	*r = Rule(rule)
	return nil
}

type LogEntry struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Target  string `json:"target"`
	Started string `json:"started"`
	Ended   string `json:"ended"`
	Result  string `json:"result"`
}

type KnownHost struct {
	Host string `json:"host"`
	Port uint16 `json:"port"`
	Key  string `json:"key"`
}

type Settings struct {
	LightUI          bool          `json:"light_ui"`
	UIFollowSystem   bool          `json:"ui_follow_system"`
	ColorScheme      string        `json:"color_scheme"`
	FontFamily       string        `json:"font_family"`
	FontSize         float32       `json:"font_size"`
	LineHeight       float32       `json:"line_height"`
	Ligatures        bool          `json:"ligatures"`
	Scrollback       uint          `json:"scrollback"`
	TermType         string        `json:"term_type"`
	KeepaliveSecs    uint64        `json:"keepalive_secs"`
	Cursor           string        `json:"cursor"`
	CursorBlink      bool          `json:"cursor_blink"`
	BrightenBold     bool          `json:"brighten_bold"`
	CopyOnSelect     bool          `json:"copy_on_select"`
	OpenLinks        bool          `json:"open_links"`
	ClipboardWrite   bool          `json:"clipboard_write"`
	RightClickPaste  bool          `json:"right_click_paste"`
	SkipCloseConfirm bool          `json:"skip_close_confirm"`
	LocalShell       string        `json:"local_shell"`
	ShowGroups       bool          `json:"show_groups"`
	Serial           SerialOptions `json:"serial"`
	// The extra prompts a Telnet login answers, separated by commas.
	TelnetUserPrompts     string `json:"telnet_user_prompts"`
	TelnetPasswordPrompts string `json:"telnet_password_prompts"`
	// SkippedUpdate is the release tag the user chose not to be offered again.
	SkippedUpdate string `json:"skipped_update"`
	// DownloadFolder is where a clicked file path downloads to; "" is the
	// system's Downloads folder.
	DownloadFolder string `json:"download_folder"`
	// Language is the code of the interface's language; "" is the system's.
	Language string `json:"language,omitempty"`
}

func DefaultSettings() Settings {
	return Settings{
		ColorScheme: "Default Dark", FontSize: 14, LineHeight: 1, Ligatures: true, Scrollback: 40_000, TermType: "xterm-256color",
		KeepaliveSecs: 60, Cursor: "Block", CursorBlink: true, BrightenBold: true, RightClickPaste: true, CopyOnSelect: true, OpenLinks: true,
		Serial: DefaultSerialOptions(),
	}
}

func (s *Settings) UnmarshalJSON(raw []byte) error {
	type fields Settings
	settings := fields(DefaultSettings())
	if err := json.Unmarshal(raw, &settings); err != nil {
		return err
	}
	*s = Settings(settings)
	return nil
}

type Data struct {
	Hosts      []Host      `json:"hosts"`
	Identities []Identity  `json:"identities"`
	Keys       []KeyEntry  `json:"keys"`
	Snippets   []Snippet   `json:"snippets"`
	Rules      []Rule      `json:"rules"`
	KnownHosts []KnownHost `json:"known_hosts"`
	Logs       []LogEntry  `json:"logs"`
	Settings   Settings    `json:"settings"`
}

func DefaultData() Data {
	return Data{
		Hosts: []Host{}, Identities: []Identity{}, Keys: []KeyEntry{}, Snippets: []Snippet{},
		Rules: []Rule{}, KnownHosts: []KnownHost{}, Logs: []LogEntry{}, Settings: DefaultSettings(),
	}
}

func cloneOptionalString(value *string) *string {
	if value == nil {
		return nil
	}
	copy := *value
	return &copy
}

func cloneHost(host Host) Host {
	host.KeyID = cloneOptionalString(host.KeyID)
	host.IdentityID = cloneOptionalString(host.IdentityID)
	host.JumpID = cloneOptionalString(host.JumpID)
	host.StartupSnippet = cloneOptionalString(host.StartupSnippet)
	return host
}

func (d Data) clone() Data {
	// Empty slices serialize as arrays and can be reopened by earlier versions.
	d.Hosts = append([]Host{}, d.Hosts...)
	for i := range d.Hosts {
		d.Hosts[i] = cloneHost(d.Hosts[i])
	}
	d.Identities = append([]Identity{}, d.Identities...)
	for i := range d.Identities {
		d.Identities[i].KeyID = cloneOptionalString(d.Identities[i].KeyID)
	}
	d.Keys = append([]KeyEntry{}, d.Keys...)
	d.Snippets = append([]Snippet{}, d.Snippets...)
	d.Rules = append([]Rule{}, d.Rules...)
	d.KnownHosts = append([]KnownHost{}, d.KnownHosts...)
	d.Logs = append([]LogEntry{}, d.Logs...)
	return d
}

type Store struct {
	mu   sync.RWMutex
	dir  string
	data Data
	// raw is data.json as this process last read or wrote it, and seen its
	// size and time, to notice another process's save.
	raw  []byte
	seen os.FileInfo
	// failedTries are the IDs of the log entries of connections that keep
	// failing, by title and target; mu guards it.
	failedTries map[[2]string]string
}

func (s *Store) Dir() string { return s.dir }

func NewRecordID() string {
	var bytes [16]byte
	if _, err := rand.Read(bytes[:]); err != nil {
		panic("generate record ID: " + err.Error())
	}
	bytes[6] = (bytes[6] & 0x0f) | 0x40
	bytes[8] = (bytes[8] & 0x3f) | 0x80
	return hex.EncodeToString(bytes[:])
}

func defaultStoreDir() (string, error) {
	var base string
	var err error
	switch runtime.GOOS {
	case "windows", "darwin":
		base, err = os.UserConfigDir()
	default:
		base = os.Getenv("XDG_DATA_HOME")
		if !filepath.IsAbs(base) {
			home, homeErr := os.UserHomeDir()
			base, err = filepath.Join(home, ".local", "share"), homeErr
		}
	}
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "kaliumterm"), nil
}

// moveLegacyStoreDir renames the data folder saved under one of the app's
// former names. It does nothing once dir exists and holds anything.
func moveLegacyStoreDir(dir string) error {
	if info, err := os.Lstat(dir); err == nil {
		// Only an empty real folder may be replaced; never remove a file or link.
		if !info.IsDir() || os.Remove(dir) != nil {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Newest first: the app was called KryoTerm, then KyroTerm.
	for _, old := range []struct{ folder, app string }{{"kyroterm", "KyroTerm"}, {"kryoterm", "KryoTerm"}} {
		legacy := filepath.Join(filepath.Dir(dir), old.folder)
		if _, err := os.Lstat(legacy); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		if err := os.Rename(legacy, dir); err != nil {
			if _, statErr := os.Lstat(dir); statErr == nil {
				return nil // another KaliumTerm process moved it first
			}
			return fmt.Errorf(i18n.T("move saved data from %s to %s (close %s, then start KaliumTerm again): %w"), legacy, dir, old.app, err)
		}
		return nil
	}
	return nil
}

func OpenStore(dir string) (*Store, error) {
	if dir == "" {
		var err error
		dir, err = defaultStoreDir()
		if err != nil {
			return nil, err
		}
		if err := moveLegacyStoreDir(dir); err != nil {
			return nil, err
		}
	}
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	store := &Store{dir: dir, data: DefaultData()}
	if err := store.reload(); err != nil {
		return nil, err
	}
	return store, nil
}

func (s *Store) Snapshot() Data {
	s.mu.RLock()
	if !s.stale() {
		defer s.mu.RUnlock()
		return s.data.clone()
	}
	s.mu.RUnlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.reload() // the error shows again at the next Update
	return s.data.clone()
}

// stale reports whether data.json changed on disk since this process read or
// wrote it. The caller holds s.mu.
func (s *Store) stale() bool {
	info, err := os.Stat(filepath.Join(s.dir, "data.json"))
	return err == nil && (s.seen == nil || !os.SameFile(info, s.seen) || info.Size() != s.seen.Size() || !info.ModTime().Equal(s.seen.ModTime()))
}

// reload adopts data.json when another KaliumTerm window, or an earlier
// version, saved it since this process last read or wrote it. The
// caller holds s.mu.
func (s *Store) reload() error {
	path := filepath.Join(s.dir, "data.json")
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf(i18n.T("read saved data at %s: %w"), path, err)
	}
	disk, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf(i18n.T("read saved data at %s: %w"), path, err)
	}
	if s.raw != nil && bytes.Equal(disk, s.raw) {
		s.seen = info
		return nil
	}
	fresh := DefaultData()
	if err := json.Unmarshal(disk, &fresh); err != nil {
		return fmt.Errorf(i18n.T("read saved data at %s: %w"), path, err)
	}
	s.data, s.raw, s.seen = fresh, disk, info
	return nil
}

// DropReferences removes what points at the record id, which is being
// deleted: its forwarding rules, and its use as a key, identity or jump host.
func (d *Data) DropReferences(id string) {
	d.Rules = slices.DeleteFunc(d.Rules, func(r Rule) bool { return r.HostID == id })
	unset := func(ref **string) {
		if *ref != nil && **ref == id {
			*ref = nil
		}
	}
	for i := range d.Hosts {
		unset(&d.Hosts[i].KeyID)
		unset(&d.Hosts[i].IdentityID)
		unset(&d.Hosts[i].JumpID)
	}
	for i := range d.Identities {
		unset(&d.Identities[i].KeyID)
	}
}

// Update commits a complete snapshot before publishing it to readers.
func (s *Store) Update(edit func(*Data) error) error {
	return s.withWriteLock(func() error { return s.update(edit) })
}

func (s *Store) withWriteLock(fn func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	// The lock must survive replacement of data.json.
	lock, err := os.OpenFile(filepath.Join(s.dir, "data.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	if err := lockFile(lock); err != nil {
		return fmt.Errorf(i18n.T("lock saved data: %w"), err)
	}
	return fn()
}

func (s *Store) update(edit func(*Data) error) error {
	if err := s.reload(); err != nil {
		return err
	}
	next := s.data.clone()
	if err := edit(&next); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(next, "", "  ")
	if err != nil {
		return fmt.Errorf(i18n.T("serialize saved data: %w"), err)
	}
	path := filepath.Join(s.dir, "data.json")
	if err := ReplacePrivateFile(path, raw); err != nil {
		return fmt.Errorf(i18n.T("save data: %w"), err)
	}
	s.data, s.raw, s.seen = next, raw, nil
	if info, err := os.Stat(path); err == nil {
		s.seen = info
	}
	return nil
}

func (s *Store) Host(id string) (Host, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	for _, host := range s.data.Hosts {
		if host.ID == id {
			return cloneHost(host), true
		}
	}
	return Host{}, false
}

func (s *Store) KeyPath(id string) (string, error) {
	if len(id) != 32 {
		return "", errors.New(i18n.T("invalid key ID"))
	}
	if _, err := hex.DecodeString(id); err != nil {
		return "", errors.New(i18n.T("invalid key ID"))
	}
	return filepath.Join(s.dir, "keys", id), nil
}

func (s *Store) WriteKey(id string, pem []byte) error {
	path, err := s.KeyPath(id)
	if err != nil {
		return err
	}
	return ReplacePrivateFile(path, pem)
}

// ReplaceKey keeps the old file until the new public key is committed.
func (s *Store) ReplaceKey(id string, raw []byte, public string) error {
	path, err := s.KeyPath(id)
	if err != nil {
		return err
	}
	return s.withWriteLock(func() error {
		return replaceKeyFile(path, raw, func(replacing bool) error {
			return s.update(func(data *Data) error {
				for i := range data.Keys {
					key := &data.Keys[i]
					if key.ID != id {
						continue
					}
					if public != "" || replacing {
						kind, _, _ := strings.Cut(public, " ")
						key.Kind, key.Public = cmp.Or(kind, "Locked key"), public
					}
					return nil
				}
				return errors.New(i18n.T("key not found"))
			})
		})
	})
}

func replaceKeyFile(path string, raw []byte, save func(bool) error) error {
	backup := path + "." + NewRecordID() + ".bak"
	err := os.Link(path, backup)
	replacing := err == nil
	if !replacing && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf(i18n.T("back up private key: %w"), err)
	}
	err = ReplacePrivateFile(path, raw)
	if err == nil {
		if err = save(replacing); err != nil {
			if !replacing {
				return errors.Join(err, os.Remove(path))
			}
			if restore := os.Rename(backup, path); restore != nil {
				return errors.Join(err, fmt.Errorf(i18n.T("restore failed, previous key kept at %s: %w"), backup, restore))
			}
			return err
		}
	}
	if replacing {
		if cleanup := os.Remove(backup); cleanup != nil {
			return errors.Join(err, fmt.Errorf(i18n.T("remove private key backup: %w"), cleanup))
		}
	}
	return err
}

func ReplacePrivateFile(path string, contents []byte) error {
	parent := filepath.Dir(path)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return err
	}
	temp, err := os.CreateTemp(parent, ".kaliumterm-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if err := privatefile.RestrictToOwner(temp.Name()); err != nil {
		_ = temp.Close()
		return err
	}
	if _, err := temp.Write(contents); err != nil {
		_ = temp.Close()
		return err
	}
	syncErr := temp.Sync()
	closeErr := temp.Close()
	if err := errors.Join(syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

// AddLog saves a session's log entry. failedTry is a connection that was not
// made: repeated ones are one entry, or a long outage would push every other
// session out of the list.
func (s *Store) AddLog(entry LogEntry, failedTry bool) error {
	if entry.ID == "" {
		entry.ID = NewRecordID()
	}
	return s.Update(func(data *Data) error {
		connection := [2]string{entry.Title, entry.Target}
		if failedTry {
			id := s.failedTries[connection]
			if i := slices.IndexFunc(data.Logs, func(l LogEntry) bool { return l.ID == id }); i >= 0 && data.Logs[i].Result == entry.Result {
				data.Logs[i].Ended = entry.Ended
				return nil
			}
		}
		data.Logs = append([]LogEntry{entry}, data.Logs...)
		data.Logs = data.Logs[:min(len(data.Logs), MaxSessionLogs)]
		if !failedTry {
			delete(s.failedTries, connection)
			return nil
		}
		if s.failedTries == nil {
			s.failedTries = make(map[[2]string]string)
		}
		s.failedTries[connection] = entry.ID
		return nil
	})
}

// ImportSSHConfig adds the hosts of config that are not saved yet. Those with
// settings that hosts do not have keep their alias as the address when config
// is the user's own, so that ssh applies them; else partial names them.
func (s *Store) ImportSSHConfig(config string, own bool) (added int, partial []string, err error) {
	hosts, incomplete := ParseSSHConfig(config)
	err = s.Update(func(data *Data) error {
		labels := make(map[string]bool, len(data.Hosts))
		for _, host := range data.Hosts {
			labels[host.Label] = true
		}
		for _, host := range hosts {
			if !labels[host.Label] {
				if incomplete[host.Label] {
					if own {
						// ssh finds the port by the alias too; a port here would override it.
						host.Address, host.Port = host.Label, 0
					} else {
						partial = append(partial, host.Label)
					}
				}
				data.Hosts = append(data.Hosts, host)
				labels[host.Label] = true
				added++
			}
		}
		return nil
	})
	if err != nil {
		return 0, nil, err
	}
	return added, partial, nil
}

// ParseSSHConfig reads the hosts of an SSH config. incomplete holds the
// labels of those with other settings than an address, user and port, their own
// or from a block for several hosts.
func ParseSSHConfig(config string) (hosts []Host, incomplete map[string]bool) {
	incomplete = map[string]bool{}
	var current *Host
	block := []string{"*"} // the patterns of the block being read; global settings are for every host
	var shared [][]string  // the patterns of the blocks for several hosts that have settings
	for _, line := range strings.Split(config, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#") {
			continue
		}
		split := strings.IndexFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == '=' })
		if split < 0 {
			continue
		}
		key := strings.ToLower(line[:split])
		rest := strings.ReplaceAll(line[split:], "\t", " ")
		// OpenSSH ends a value at a # after a space and outside quotes:
		// "Port 2222 # lab".
		for i, quoted := 1, false; i < len(rest); i++ {
			if rest[i] == '"' {
				quoted = !quoted
			} else if rest[i] == '#' && rest[i-1] == ' ' && !quoted {
				rest = rest[:i]
				break
			}
		}
		value := strings.Trim(strings.TrimSpace(strings.TrimLeft(rest, "= ")), "\"")
		switch key {
		case "host", "match":
			current = nil
			aliases := strings.Fields(strings.ReplaceAll(value, "\"", ""))
			block = aliases
			if key == "match" { // its conditions are not evaluated: it may be for any host
				block = []string{"*"}
			}
			if key == "host" && !strings.ContainsAny(value, "*?!") && len(aliases) > 0 {
				name := aliases[0]
				hosts = append(hosts, Host{ID: NewRecordID(), Protocol: ProtocolSSH, Port: DefaultSSHPort, Label: name, Address: name})
				current = &hosts[len(hosts)-1]
			}
		case "hostname", "user", "port":
			if current == nil {
				shared = append(shared, block)
				continue
			}
			switch key {
			case "hostname":
				current.Address = value
			case "user":
				current.Username = value
			case "port":
				if port, err := ParseConnectionPort(value); err == nil {
					current.Port = port
				} else {
					current.Port = DefaultSSHPort
				}
			}
		default:
			if current != nil {
				incomplete[current.Label] = true
			} else {
				shared = append(shared, block)
			}
		}
	}
	for _, host := range hosts {
		if slices.ContainsFunc(shared, func(patterns []string) bool { return sshPatternsMatch(patterns, host.Label) }) {
			incomplete[host.Label] = true
		}
	}
	return hosts, incomplete
}

// sshPatternsMatch reports whether the patterns of a Host line are for alias:
// one of them matches it, and none after a ! does.
func sshPatternsMatch(patterns []string, alias string) bool {
	found := false
	for _, pattern := range patterns {
		pattern, not := strings.CutPrefix(pattern, "!")
		if ok, _ := path.Match(pattern, alias); ok {
			if not {
				return false
			}
			found = true
		}
	}
	return found
}

func ParseConnectionPort(value string) (uint16, error) {
	port, err := strconv.ParseUint(value, 10, 16)
	if err != nil || port == 0 {
		return 0, errors.New(i18n.T("port must be between 1 and 65535"))
	}
	return uint16(port), nil
}

func (d Data) Groups() []string {
	groups := make([]string, 0)
	seen := make(map[string]bool)
	for _, host := range d.Hosts {
		if host.Group != "" && !seen[host.Group] {
			groups = append(groups, host.Group)
			seen[host.Group] = true
		}
	}
	slices.Sort(groups)
	return groups
}

package termius

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"kaliumterm/credential"
	"kaliumterm/i18n"
	"kaliumterm/putty"
	"kaliumterm/storage"
)

const maxTermiusImportFile = 64 << 20

type termiusRecord map[string]any
type termiusRecords map[string][]termiusRecord

func (record termiusRecord) text(field string) string {
	value, _ := record[field].(string)
	return value
}

func (record termiusRecord) number(field string) (int64, bool) {
	value := record[field]
	switch n := value.(type) {
	case int64:
		return n, true
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case string:
		i, err := strconv.ParseInt(n, 10, 64)
		return i, err == nil
	case float64:
		if n >= -1<<63 && n < 1<<63 && n == float64(int64(n)) {
			return int64(n), true
		}
	}
	return 0, false
}

func (record termiusRecord) port(field string, fallback uint16) uint16 {
	if port, ok := record.number(field); ok && port > 0 && port <= 65535 {
		return uint16(port)
	}
	return fallback
}

type termiusIndex struct {
	local  map[int64]termiusRecord
	server map[int64]termiusRecord
}

type termiusLibrary struct {
	records termiusRecords
	index   map[string]termiusIndex
}

func termiusIndexRecords(records termiusRecords) termiusLibrary {
	library := termiusLibrary{records: make(termiusRecords), index: make(map[string]termiusIndex)}
	for kind, list := range records {
		index := termiusIndex{local: make(map[int64]termiusRecord), server: make(map[int64]termiusRecord)}
		for _, record := range list {
			if record == nil || strings.Contains(strings.ToLower(record.text("status")), "delete") {
				continue
			}
			library.records[kind] = append(library.records[kind], record)
			if number, found := record.number("local_id"); found {
				index.local[number] = record
			}
			if number, found := record.number("id"); found {
				index.server[number] = record
			}
		}
		slices.SortStableFunc(library.records[kind], func(a, b termiusRecord) int {
			left, _ := a.number("local_id")
			right, _ := b.number("local_id")
			switch {
			case left < right:
				return -1
			case left > right:
				return 1
			default:
				return 0
			}
		})
		library.index[kind] = index
	}
	return library
}

func (library termiusLibrary) follow(record termiusRecord, field, kind string) termiusRecord {
	reference, ok := record[field].(map[string]any)
	if !ok {
		return nil
	}
	ref := termiusRecord(reference)
	index := library.index[kind]
	if id, ok := ref.number("local_id"); ok && index.local[id] != nil {
		return index.local[id]
	}
	if id, ok := ref.number("id"); ok {
		return index.server[id]
	}
	return nil
}

func (library termiusLibrary) groups(host termiusRecord) []termiusRecord {
	var groups []termiusRecord
	group := library.follow(host, "group", "groups")
	for group != nil && len(groups) < 16 {
		groups = append(groups, group)
		group = library.follow(group, "parent_group", "groups")
	}
	return groups
}

func (library termiusLibrary) config(host termiusRecord, groups []termiusRecord, field, kind string) termiusRecord {
	if own := library.follow(host, field, kind); own != nil {
		return own
	}
	for _, group := range groups {
		if inherited := library.follow(group, field, kind); inherited != nil {
			return inherited
		}
	}
	return nil
}

func termiusReadRecords(path string) (termiusRecords, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("select the Termius IndexedDB folder or a records file")
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, errors.New(i18n.T("Termius import source is unavailable"))
	}
	if info.IsDir() {
		return termiusReadIndexedDB(path)
	}
	if !info.Mode().IsRegular() || info.Size() > maxTermiusImportFile {
		return nil, errors.New(i18n.T("Termius records file is unavailable or too large"))
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, errors.New("could not open Termius records file")
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxTermiusImportFile+1))
	if err != nil || len(raw) > maxTermiusImportFile {
		return nil, errors.New("could not read Termius records file")
	}
	defer clear(raw)
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.UseNumber()
	var records termiusRecords
	if err := reader.Decode(&records); err != nil || reader.Decode(new(any)) != io.EOF {
		return nil, errors.New("expected a JSON object of Termius record collections")
	}
	return records, nil
}

func Import(store *storage.Store, path string, includeSecrets bool) (int, error) {
	return importTermiusWithKey(store, path, includeSecrets, credential.ReadTermiusLocalKey)
}

func importTermiusWithKey(store *storage.Store, path string, includeSecrets bool, loadKey func() ([]byte, error)) (int, error) {
	records, err := termiusReadRecords(path)
	if err != nil {
		return 0, err
	}
	if err := termiusUnlockRecords(records, includeSecrets, loadKey); err != nil {
		return 0, err
	}
	library := termiusIndexRecords(records)
	if len(library.records["hosts"])+len(library.records["ssh_identities"])+len(library.records["snippets"])+
		len(library.records["known_hosts"])+len(library.records["keys"]) == 0 {
		return 0, errors.New(i18n.T("Termius records file has no supported entries"))
	}
	return importTermiusLibrary(store, library, includeSecrets)
}

type termiusImport struct {
	store          *storage.Store
	data           *storage.Data
	library        termiusLibrary
	keyIDs         map[int64]string
	identityIDs    map[int64]string
	snippetIDs     map[int64]string
	hostIDs        map[int64]string
	writtenKeys    []string
	writtenSecrets []string
	includeSecrets bool
	added          int
	skippedKeys    []error
}

// errBadTermiusKey is a key that cannot be read; the import goes on without it.
var errBadTermiusKey = i18n.Error("invalid private key")

func importTermiusLibrary(store *storage.Store, library termiusLibrary, includeSecrets bool) (int, error) {
	work := termiusImport{
		store: store, library: library, includeSecrets: includeSecrets,
		keyIDs: make(map[int64]string), identityIDs: make(map[int64]string),
		snippetIDs: make(map[int64]string), hostIDs: make(map[int64]string),
	}
	err := store.Update(func(data *storage.Data) error {
		work.data = data
		if err := work.importKeys(); err != nil {
			return err
		}
		if err := work.importIdentities(); err != nil {
			return err
		}
		work.importSnippets()
		if err := work.importHosts(); err != nil {
			return err
		}
		work.importRules()
		work.importKnownHosts()
		return nil
	})
	if err != nil {
		for _, id := range work.writtenSecrets {
			err = errors.Join(err, credential.Set(id, ""))
		}
		for _, id := range work.writtenKeys {
			if path, pathErr := store.KeyPath(id); pathErr == nil {
				err = errors.Join(err, os.Remove(path))
			}
		}
		return 0, err
	}
	if len(work.skippedKeys) != 0 {
		return work.added, fmt.Errorf("imported %d records, some keys could not be imported: %w", work.added, errors.Join(work.skippedKeys...))
	}
	return work.added, nil
}

func (work *termiusImport) saveCredential(id, value string) error {
	if !work.includeSecrets || value == "" {
		return nil
	}
	if err := credential.Set(id, value); err != nil {
		return fmt.Errorf("save KaliumTerm credential: %w", err)
	}
	work.writtenSecrets = append(work.writtenSecrets, id)
	return nil
}

func termiusRemember(ids map[int64]string, record termiusRecord, id string) {
	if number, ok := record.number("local_id"); ok {
		ids[number] = id
	}
}

func termiusMapped(ids map[int64]string, record termiusRecord) *string {
	number, ok := record.number("local_id")
	if id := ids[number]; ok && id != "" {
		return &id
	}
	return nil
}

func (work *termiusImport) importKeys() error {
	if !work.includeSecrets {
		return nil
	}
	for _, record := range work.library.records["keys"] {
		private := strings.TrimSpace(strings.ReplaceAll(record.text("private_key"), "\r\n", "\n"))
		if private == "" {
			continue
		}
		raw := []byte(private + "\n")
		id, err := work.importKey(record, raw)
		clear(raw)
		if errors.Is(err, errBadTermiusKey) {
			work.skippedKeys = append(work.skippedKeys, fmt.Errorf("%q: %w", record.text("label"), err))
			continue
		}
		if err != nil {
			return err
		}
		termiusRemember(work.keyIDs, record, id)
	}
	return nil
}

func (work *termiusImport) importKey(record termiusRecord, raw []byte) (string, error) {
	block, tail := pem.Decode(raw)
	if block == nil || len(bytes.TrimSpace(tail)) != 0 || !strings.HasSuffix(block.Type, "PRIVATE KEY") {
		return "", errBadTermiusKey
	}
	defer clear(block.Bytes)
	public := termiusPublicKey(record.text("public_key"))
	if block.Type == "OPENSSH PRIVATE KEY" {
		key, err := putty.DecodeExistingOpenSSHKey(raw, block.Bytes)
		if err != nil {
			return "", errBadTermiusKey
		}
		public = key.Public
	}
	for _, saved := range work.data.Keys {
		path, err := work.store.KeyPath(saved.ID)
		if err != nil {
			continue
		}
		existing, err := os.ReadFile(path)
		equal := err == nil && bytes.Equal(existing, raw)
		clear(existing)
		if equal {
			return saved.ID, nil
		}
	}
	id := storage.NewRecordID()
	if err := work.store.WriteKey(id, raw); err != nil {
		return "", fmt.Errorf("save Termius key in KaliumTerm: %w", err)
	}
	work.writtenKeys = append(work.writtenKeys, id)
	if err := work.saveCredential(id, record.text("passphrase")); err != nil {
		return "", err
	}
	kind, _, known := strings.Cut(public, " ")
	if !known {
		kind = "Locked key"
	}
	work.data.Keys = append(work.data.Keys, storage.KeyEntry{ID: id, Label: record.text("label"), Kind: kind, Public: public})
	work.added++
	return id, nil
}

func (work *termiusImport) importIdentities() error {
	for _, record := range work.library.records["ssh_identities"] {
		label, username := record.text("label"), record.text("username")
		if label == "" || record["is_visible"] == false {
			continue
		}
		// Reuse only a same-named identity that holds no key or password; one
		// that does could be another server's, so the import adds its own.
		found := slices.IndexFunc(work.data.Identities, func(existing storage.Identity) bool {
			if label != existing.Label || username != existing.Username || existing.KeyID != nil {
				return false
			}
			secret, _ := credential.Get(existing.ID) // last: it starts a program on Linux
			return secret == ""
		})
		if found >= 0 {
			termiusRemember(work.identityIDs, record, work.data.Identities[found].ID)
			continue
		}
		key := work.library.follow(record, "ssh_key", "keys")
		identity := storage.Identity{ID: storage.NewRecordID(), Label: label, Username: username, KeyID: termiusMapped(work.keyIDs, key)}
		if err := work.saveCredential(identity.ID, record.text("password")); err != nil {
			return err
		}
		work.data.Identities = append(work.data.Identities, identity)
		work.added++
		termiusRemember(work.identityIDs, record, identity.ID)
	}
	return nil
}

func (work *termiusImport) importSnippets() {
	for _, record := range work.library.records["snippets"] {
		name, script := record.text("label"), record.text("script")
		found := slices.IndexFunc(work.data.Snippets, func(existing storage.Snippet) bool {
			return name == existing.Name && script == existing.Script
		})
		if found >= 0 {
			termiusRemember(work.snippetIDs, record, work.data.Snippets[found].ID)
			continue
		}
		service := work.library.follow(record, "package", "snippets_packages")
		snippet := storage.Snippet{ID: storage.NewRecordID(), Name: name, Script: script, Package: service.text("label")}
		work.data.Snippets = append(work.data.Snippets, snippet)
		work.added++
		termiusRemember(work.snippetIDs, record, snippet.ID)
	}
}

func (work *termiusImport) importHosts() error {
	library := work.library
	tags := make(map[int64][]string)
	for _, link := range library.records["tag_hosts"] {
		host := library.follow(link, "host", "hosts")
		if number, ok := host.number("local_id"); ok {
			tag := library.follow(link, "tag", "tags").text("label")
			if tag != "" {
				tags[number] = append(tags[number], tag)
			}
		}
	}
	linkedIdentities := make(map[int64]termiusRecord)
	for _, link := range library.records["ssh_config_identities"] {
		config := library.follow(link, "ssh_config", "ssh_configs")
		if number, ok := config.number("local_id"); ok && linkedIdentities[number] == nil {
			linkedIdentities[number] = library.follow(link, "identity", "ssh_identities")
		}
	}
	for _, record := range library.records["hosts"] {
		address := strings.TrimSpace(record.text("address"))
		if address == "" {
			continue
		}
		host := storage.Host{ID: storage.NewRecordID(), Label: record.text("label"), Address: address, Protocol: storage.ProtocolSSH, Port: storage.DefaultSSHPort}
		groups := library.groups(record)
		path := make([]string, len(groups))
		for i, group := range groups {
			path[len(path)-i-1] = group.text("label")
		}
		host.Group = strings.Join(path, " / ")
		if number, ok := record.number("local_id"); ok {
			host.Tags = strings.Join(tags[number], ", ")
		}
		config := library.config(record, groups, "ssh_config", "ssh_configs")
		if config == nil {
			config = library.config(record, groups, "telnet_config", "telnet_configs")
			if config != nil {
				host.Protocol, host.Port = storage.ProtocolTelnet, storage.DefaultTelnetPort
			}
		}
		host.Port = config.port("port", host.Port)
		host.Latin1 = strings.EqualFold(config.text("charset"), "ISO-8859-1")
		host.StartupSnippet = termiusMapped(work.snippetIDs, library.follow(config, "startup_snippet", "snippets"))
		identity := library.follow(config, "identity", "ssh_identities")
		if identity == nil && host.Protocol == storage.ProtocolSSH {
			if number, ok := config.number("local_id"); ok {
				identity = linkedIdentities[number]
			}
		}
		host.IdentityID = termiusMapped(work.identityIDs, identity)
		if host.IdentityID == nil {
			host.Username = identity.text("username")
			host.KeyID = termiusMapped(work.keyIDs, library.follow(identity, "ssh_key", "keys"))
		}
		found := slices.IndexFunc(work.data.Hosts, func(existing storage.Host) bool {
			return host.Title() == existing.Title() && host.Address == existing.Address &&
				host.Protocol == existing.Protocol && host.Port == existing.Port && host.Username == existing.Username
		})
		if found >= 0 {
			termiusRemember(work.hostIDs, record, work.data.Hosts[found].ID)
			continue
		}
		if host.IdentityID == nil {
			if err := work.saveCredential(host.ID, identity.text("password")); err != nil {
				return err
			}
		}
		work.data.Hosts = append(work.data.Hosts, host)
		work.added++
		termiusRemember(work.hostIDs, record, host.ID)
	}
	return nil
}

func (work *termiusImport) importRules() {
	for _, record := range work.library.records["pf_rules"] {
		host := termiusMapped(work.hostIDs, work.library.follow(record, "host", "hosts"))
		bindPort := record.port("local_port", 0)
		if host == nil || bindPort == 0 {
			continue
		}
		rule := storage.Rule{ID: storage.NewRecordID(), Label: record.text("label"), HostID: *host,
			Kind: "Local", BindAddress: "127.0.0.1", BindPort: bindPort, DestHost: "localhost", DestPort: 80}
		switch record.text("pf_type") {
		case "Remote Rule":
			rule.Kind = "Remote"
		case "Dynamic Rule":
			rule.Kind = "Dynamic"
		}
		if bind := record.text("bound_address"); bind != "" {
			rule.BindAddress = bind
		}
		if rule.Kind != "Dynamic" {
			if destination := record.text("hostname"); destination != "" {
				rule.DestHost = destination
			}
			rule.DestPort = record.port("remote_port", rule.DestPort)
		}
		if !slices.ContainsFunc(work.data.Rules, func(existing storage.Rule) bool {
			return rule.HostID == existing.HostID && rule.Kind == existing.Kind &&
				rule.BindPort == existing.BindPort && rule.DestHost == existing.DestHost && rule.DestPort == existing.DestPort
		}) {
			work.data.Rules = append(work.data.Rules, rule)
			work.added++
		}
	}
}

func termiusPublicKey(value string) string {
	fields := strings.Fields(value)
	if len(fields) < 2 {
		return ""
	}
	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return ""
	}
	keyType, remainder, valid := putty.ReadSSHString(blob)
	if !valid || string(keyType) != fields[0] || len(remainder) == 0 {
		return ""
	}
	return fields[0] + " " + fields[1]
}

func (work *termiusImport) importKnownHosts() {
	for _, record := range work.library.records["known_hosts"] {
		key := termiusPublicKey(record.text("key"))
		if key == "" {
			continue
		}
		for _, address := range strings.Split(record.text("hostnames"), ",") {
			host, port := address, uint16(storage.DefaultSSHPort)
			if strings.HasPrefix(address, "[") {
				trimmed, rawPort, ok := strings.Cut(address[1:], "]:")
				if !ok {
					continue
				}
				var err error
				if port, err = storage.ParseConnectionPort(rawPort); err != nil {
					continue
				}
				host = trimmed
			}
			if host == "" || strings.ContainsAny(host, " \t\r\n*?!|@#[]") {
				continue
			}
			if !slices.ContainsFunc(work.data.KnownHosts, func(existing storage.KnownHost) bool {
				return existing.Host == host && existing.Port == port
			}) {
				work.data.KnownHosts = append(work.data.KnownHosts, storage.KnownHost{Host: host, Port: port, Key: key})
				work.added++
			}
		}
	}
}

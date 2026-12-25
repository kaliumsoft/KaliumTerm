package termius

import (
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"slices"
	"strings"
	"testing"

	"golang.org/x/crypto/nacl/secretbox"

	"kaliumterm/credential"
	"kaliumterm/putty"
	"kaliumterm/storage"
)

func TestTermiusImportRelationships(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "records.json")
	sshKey := putty.AppendSSHString(nil, []byte("ssh-ed25519"))
	sshKey = putty.AppendSSHString(sshKey, make([]byte, 32))
	encoded := "ssh-ed25519 " + base64.StdEncoding.EncodeToString(sshKey)
	fixture := `{
		"hosts":[{"local_id":1,"label":"Primary","address":"primary.test","group":{"local_id":3}},{"local_id":2,"address":"legacy.test","telnet_config":{"id":551}},{"local_id":4,"status":"Deleted","address":"removed.test"}],
		"groups":[{"id":91,"local_id":9,"label":"Production"},{"local_id":3,"label":"EU","parent_group":{"id":91},"ssh_config":{"local_id":2}}],
		"ssh_configs":[{"local_id":2,"port":"2222","startup_snippet":{"local_id":3}}],
		"telnet_configs":[{"id":551,"local_id":6,"charset":"ISO-8859-1","port":23,"identity":{"local_id":4}}],
		"ssh_identities":[{"local_id":1,"label":"Ops user","username":"ops","password":"synthetic-only"},{"local_id":4,"label":"Console","username":"console","is_visible":false}],
		"ssh_config_identities":[{"ssh_config":{"local_id":2},"identity":{"local_id":1}}],
		"tag_hosts":[{"host":{"local_id":1},"tag":{"local_id":2}}],
		"tags":[{"local_id":2,"label":"production"}],
		"snippets":[{"local_id":3,"label":"Working directory","script":"pwd","package":{"local_id":1}}],
		"snippets_packages":[{"local_id":1,"label":"Utilities"}],
		"pf_rules":[{"label":"Loopback","host":{"local_id":1},"pf_type":"Dynamic Rule","local_port":1080},{"label":"Web","host":{"local_id":1},"pf_type":"Local Rule","local_port":8080}],
		"known_hosts":[{"hostnames":"primary.test,[legacy.test]:23,*.test,|obfuscated","key":` + termTestJSON(encoded+" comment") + `}]
	}`
	if err := os.WriteFile(path, []byte(fixture), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	if imported, err := Import(store, path, false); err != nil || imported != 8 {
		t.Fatalf("imported %d records: %v", imported, err)
	}
	state := store.Snapshot()
	host, legacy := state.Hosts[0], state.Hosts[1]
	if host.Address != "primary.test" || host.Port != 2222 || host.Group != "Production / EU" || host.Tags != "production" ||
		host.IdentityID == nil || *host.IdentityID != state.Identities[0].ID ||
		host.StartupSnippet == nil || *host.StartupSnippet != state.Snippets[0].ID ||
		state.Snippets[0].Package != "Utilities" || state.Rules[0].Kind != "Dynamic" || state.Rules[0].HostID != host.ID ||
		len(state.Rules) != 2 || state.Rules[1].DestHost != "localhost" {
		t.Fatal("imported relationships differ")
	}
	if legacy.Protocol != storage.ProtocolTelnet || legacy.Port != 23 || !legacy.Latin1 || legacy.Username != "console" {
		t.Fatal("Telnet profile differs")
	}
	if len(state.KnownHosts) != 2 || state.KnownHosts[1].Port != 23 || state.KnownHosts[1].Key != encoded {
		t.Fatal("known host normalization differs")
	}
	if imported, err := Import(store, path, false); err != nil || imported != 0 || !reflect.DeepEqual(state, store.Snapshot()) {
		t.Fatalf("duplicate import changed state: %d, %v", imported, err)
	}
	raw, err := os.ReadFile(filepath.Join(dir, "store", "data.json"))
	if err != nil || strings.Contains(string(raw), "synthetic-only") {
		t.Fatal("excluded credential entered app data")
	}
}

func termTestJSON(value string) string {
	raw, _ := json.Marshal(value)
	return string(raw)
}

func TestTermiusImportProtectedRecords(t *testing.T) {
	path := filepath.Join(t.TempDir(), "locked.json")
	marker := append([]byte{4, 1}, make([]byte, 40)...)
	raw := `{"hosts":[{"address":` + termTestJSON(base64.StdEncoding.EncodeToString(marker)) + `}]}`
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	unavailable := func() ([]byte, error) { return nil, credential.ErrTermiusKeyUnavailable }
	if added, err := importTermiusWithKey(store, path, false, unavailable); added != 0 || !errors.Is(err, errTermiusLocked) {
		t.Fatalf("protected input accepted: %d, %v", added, err)
	}
}

func TestTermiusImportEncryptedRecords(t *testing.T) {
	var key [32]byte
	key[7] = 128
	seal := func(value string, counter byte) string {
		var nonce [24]byte
		nonce[0] = counter
		wrapped := append([]byte{4, 1}, nonce[:]...)
		ciphertext := secretbox.Seal(wrapped, []byte(value), &nonce, &key)
		return base64.StdEncoding.EncodeToString(ciphertext)
	}
	fixture := termiusRecords{
		"hosts": {
			{"local_id": 1, "label": seal("Remote logs", 0), "address": seal("logs.test", 1), "ssh_config": map[string]int{"local_id": 1}},
			{"local_id": 2, "status": seal("Deleted", 2), "address": seal("removed.test", 3)},
		},
		"ssh_configs": {{"local_id": 1, "port": seal("2200", 4), "identity": map[string]int{"local_id": 1}}},
		"ssh_identities": {{
			"local_id": 1, "label": seal("Operator", 5), "username": seal("operator", 6),
			// A corrupt password is outside the metadata-only import.
			"password": base64.StdEncoding.EncodeToString(append([]byte{4, 1}, make([]byte, 40)...)),
		}},
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "encrypted-records.json")
	raw, err := json.Marshal(fixture)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(filepath.Join(dir, "store"))
	if err != nil {
		t.Fatal(err)
	}
	loadWrongKey := func() ([]byte, error) {
		return base64.StdEncoding.AppendEncode(nil, make([]byte, 32)), nil
	}
	if count, err := importTermiusWithKey(store, path, false, loadWrongKey); count != 0 || !errors.Is(err, errTermiusLocked) {
		t.Fatalf("wrong key was accepted: %d, %v", count, err)
	}
	loads := 0
	loadKey := func() ([]byte, error) {
		loads++
		return base64.StdEncoding.AppendEncode(nil, key[:]), nil
	}
	if count, err := importTermiusWithKey(store, path, false, loadKey); count != 2 || err != nil {
		t.Fatalf("encrypted metadata import returned %d, %v", count, err)
	}
	if loads != 1 {
		t.Fatalf("expected one keychain lookup, got %d", loads)
	}
	state := store.Snapshot()
	host := state.Hosts[0]
	if host.Address != "logs.test" || host.Label != "Remote logs" || host.Port != 2200 ||
		host.IdentityID == nil || *host.IdentityID != state.Identities[0].ID || state.Identities[0].Username != "operator" {
		t.Fatal("unlocked metadata or references differ")
	}
	if count, err := importTermiusWithKey(store, path, true, loadKey); count != 0 || !errors.Is(err, errTermiusLocked) {
		t.Fatalf("corrupted encrypted credential accepted: %d, %v", count, err)
	}
}

func TestTermiusImportKeyRollback(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs the Linux keyring's limit on passphrases")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "keys.json")
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("synthetic block")}))
	data := `{"keys":[{"local_id":1,"private_key":` + termTestJSON(private) +
		`},{"local_id":2,"passphrase":"` + strings.Repeat("x", 9000) + `","private_key":` +
		termTestJSON(strings.Replace(private, "\n", "\n\n", 1)) + `}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	storeDir := filepath.Join(dir, "store")
	store, err := storage.OpenStore(storeDir)
	if err != nil {
		t.Fatal(err)
	}
	if added, err := Import(store, path, false); added != 0 || err != nil {
		t.Fatalf("metadata-only import returned %d, %v", added, err)
	}
	if added, err := Import(store, path, true); added != 0 || err == nil {
		t.Fatalf("import with an unsaved passphrase returned %d, %v", added, err)
	}
	if files, err := os.ReadDir(filepath.Join(storeDir, "keys")); err != nil || len(files) != 0 {
		t.Fatal("rolled back import left a key file")
	}
	if len(store.Snapshot().Keys) != 0 {
		t.Fatal("rolled back import left a key record")
	}
}

func termTestPart(raw []byte, part []byte) []byte {
	return append(binary.AppendUvarint(raw, uint64(len(part))), part...)
}

func termTestV8String(raw []byte, text string) []byte {
	return termTestPart(append(raw, '"'), []byte(text))
}

func TestTermiusIndexedDBLogImport(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "000010.log")
	meta := []byte{0, 0, 0, 0, 201, 0, 5, 0, 'h', 0, 'o', 0, 's', 0, 't', 0, 's'}
	key := []byte{0, 1, 1, 1, 1}
	value := []byte{1, 255, 15, 'o'}
	value = termTestV8String(value, "address")
	value = termTestV8String(value, "fixture.test")
	value = append(value, '{', 1)
	batch := binary.LittleEndian.AppendUint64(nil, 1)
	batch = binary.LittleEndian.AppendUint32(batch, 2)
	batch = termTestPart(append(batch, 1), meta)
	batch = termTestPart(batch, []byte{1})
	batch = termTestPart(append(batch, 1), key)
	batch = termTestPart(batch, value)
	header := binary.LittleEndian.AppendUint32(nil, termiusMaskedCRC([]byte{1}, batch))
	header = binary.LittleEndian.AppendUint16(header, uint16(len(batch)))
	header = append(header, 1)
	// A torn record after the batch, and a table still being written, are
	// what a running Termius leaves; the import keeps the batch.
	torn := append(append(header, batch...), append(slices.Clone(header), batch[:len(batch)-1]...)...)
	torn[len(header)+len(batch)+4] = byte(len(batch) - 1)
	if err := os.WriteFile(path, torn, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "000011.ldb"), []byte("partial"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if added, err := Import(store, dir, false); added != 1 || err != nil {
		t.Fatalf("fixture import returned %d, %v", added, err)
	}
	if got := store.Snapshot().Hosts[0].Address; got != "fixture.test" {
		t.Errorf("unexpected imported fixture address: %q", got)
	}
}

func TestTermiusSnappyOverlappingCopy(t *testing.T) {
	got, err := termiusSnappy([]byte{8, 4, 'a', 'b', 9, 2})
	if err != nil || string(got) != "abababab" {
		t.Errorf("Snappy copy returned %q, %v", got, err)
	}
}

func TestTermiusLevelTableRetainsNewestRecord(t *testing.T) {
	record := func(raw, key, value []byte) []byte {
		raw = binary.AppendUvarint(raw, 0)
		raw = binary.AppendUvarint(raw, uint64(len(key)))
		raw = binary.AppendUvarint(raw, uint64(len(value)))
		raw = append(raw, key...)
		return append(raw, value...)
	}
	block := func(raw []byte) []byte {
		return binary.LittleEndian.AppendUint32(binary.LittleEndian.AppendUint32(raw, 0), 1)
	}
	key := binary.LittleEndian.AppendUint64([]byte("fixture-key"), (7<<8)|1)
	data := block(record(nil, key, []byte("table value")))
	table := append([]byte{}, data...)
	table = append(table, 0)
	table = binary.LittleEndian.AppendUint32(table, termiusMaskedCRC(data, []byte{0}))
	indexOffset := len(table)
	handle := binary.AppendUvarint([]byte{0}, uint64(len(data)))
	index := block(record(nil, key, handle))
	table = append(table, index...)
	table = append(table, 0)
	table = binary.LittleEndian.AppendUint32(table, termiusMaskedCRC(index, []byte{0}))
	footer := binary.AppendUvarint([]byte{0, 0}, uint64(indexOffset))
	footer = binary.AppendUvarint(footer, uint64(len(index)))
	table = append(table, footer...)
	table = append(table, make([]byte, 40-len(footer))...)
	table = binary.LittleEndian.AppendUint64(table, 0xdb4775248b80fb57)
	entries := make(termiusLevelRecords)
	if err := termiusLevelTable(table, entries); err != nil {
		t.Fatal(err)
	}
	if got := entries["fixture-key"]; got.sequence != 7 || string(got.data) != "table value" {
		t.Fatal("table entry differs")
	}
	entries.set([]byte("fixture-key"), 8, nil)
	if err := termiusLevelTable(table, entries); err != nil || entries["fixture-key"].data != nil {
		t.Fatalf("older table record replaced tombstone: %v", err)
	}
	table[5] ^= 0x80
	if err := termiusLevelTable(table, entries); err == nil {
		t.Fatal("checksum-damaged table was accepted")
	}
}

func TestTermiusImportSkipsBadKey(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.json")
	private := string(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: []byte("synthetic block")}))
	data := `{"keys":[{"local_id":1,"label":"broken","private_key":"invalid"},{"local_id":2,"label":"good","private_key":` + termTestJSON(private) +
		`}],"hosts":[{"local_id":1,"label":"Box","address":"box.test"}]}`
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	added, err := Import(store, path, true)
	saved := store.Snapshot()
	if added != 2 || err == nil || !strings.Contains(err.Error(), `"broken"`) || len(saved.Keys) != 1 || saved.Keys[0].Label != "good" || len(saved.Hosts) != 1 {
		t.Fatalf("added %d, %v: %+v %+v", added, err, saved.Keys, saved.Hosts)
	}
}

package putty

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"kaliumterm/storage"
)

type puttySession struct {
	name   string
	values map[string]string
}

func decodePuttyName(name string) string {
	decoded := make([]byte, 0, len(name))
	for i := 0; i < len(name); i++ {
		if name[i] == '%' && i+2 < len(name) {
			if b, err := strconv.ParseUint(name[i+1:i+3], 16, 8); err == nil {
				decoded = append(decoded, byte(b))
				i += 2
				continue
			}
		}
		decoded = append(decoded, name[i])
	}
	if utf8.Valid(decoded) {
		return string(decoded)
	}
	var result strings.Builder
	for _, b := range decoded {
		result.WriteRune(rune(b))
	}
	return result.String()
}

func parsePuttyFile(text string) map[string]string {
	fields := make(map[string]string)
	for _, line := range strings.Split(text, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSuffix(line, "\r"), "="); ok {
			fields[key] = value
		}
	}
	return fields
}

func puttyForwards(text string, host storage.Host) []storage.Rule {
	var rules []storage.Rule
	for _, item := range strings.Split(text, ",") {
		item = strings.TrimLeft(item, "46")
		if item == "" {
			continue
		}
		source, dest, _ := strings.Cut(item[1:], "=")
		rule := storage.Rule{
			ID: storage.NewRecordID(), HostID: host.ID, Label: host.Label + " " + source,
			BindAddress: "127.0.0.1", DestHost: "localhost", DestPort: 80,
		}
		switch item[0] {
		case 'L':
			rule.Kind = "Local"
		case 'R':
			rule.Kind = "Remote"
		case 'D':
			rule.Kind = "Dynamic"
		default:
			continue
		}
		if split := strings.LastIndexByte(source, ':'); split >= 0 {
			rule.BindAddress, source = strings.Trim(source[:split], "[]"), source[split+1:]
		}
		port, err := strconv.ParseUint(source, 10, 16)
		if err != nil {
			continue
		}
		rule.BindPort = uint16(port)
		if dest == "D" {
			rule.Kind = "Dynamic"
		}
		if rule.Kind != "Dynamic" {
			split := strings.LastIndexByte(dest, ':')
			if split < 0 {
				continue
			}
			port, err = strconv.ParseUint(dest[split+1:], 10, 16)
			if err != nil {
				continue
			}
			rule.DestHost, rule.DestPort = strings.Trim(dest[:split], "[]"), uint16(port)
		}
		rules = append(rules, rule)
	}
	return rules
}

func Import(store *storage.Store) (int, error) {
	sessions, err := loadPuttySessions()
	if err != nil {
		return 0, err
	}
	return importPuttySessions(store, sessions)
}

func importPuttySessions(store *storage.Store, sessions []puttySession) (int, error) {
	added := 0
	var writtenKeys []string
	var skippedKeys []error
	err := store.Update(func(data *storage.Data) error {
		for _, session := range sessions {
			get := func(field string) string { return strings.TrimSpace(session.values[field]) }
			protocol, defaultPort := storage.ProtocolSSH, uint16(storage.DefaultSSHPort)
			switch get("Protocol") {
			case "ssh", "":
			case "telnet":
				protocol, defaultPort = storage.ProtocolTelnet, storage.DefaultTelnetPort
			case "serial":
				// A serial session fills the serial settings, once: it never
				// replaces a port the user already set.
				if path := get("SerialLine"); path != "" && data.Settings.Serial.Path == "" {
					options := storage.DefaultSerialOptions()
					options.Path = path
					if speed, err := strconv.ParseUint(get("SerialSpeed"), 10, 32); err == nil && speed != 0 {
						options.Baud = uint32(speed)
					}
					data.Settings.Serial = options
				}
				continue
			default:
				continue
			}
			username, address := get("UserName"), get("HostName")
			if at := strings.LastIndexByte(address, '@'); at >= 0 {
				username, address = address[:at], address[at+1:]
			}
			if address == "" {
				continue
			}
			port, err := storage.ParseConnectionPort(get("PortNumber"))
			if err != nil {
				port = defaultPort
			}
			host := storage.Host{
				ID: storage.NewRecordID(), Label: session.name, Address: address, Username: username,
				Protocol: protocol, Port: port, Group: "PuTTY",
				Latin1: strings.HasPrefix(get("LineCodePage"), "ISO-8859-1:"),
			}
			index := slices.IndexFunc(data.Hosts, func(saved storage.Host) bool {
				return saved.Title() == host.Title() && saved.Address == host.Address &&
					saved.Port == host.Port && saved.Protocol == host.Protocol && saved.Username == host.Username
			})
			if index < 0 {
				data.Hosts = append(data.Hosts, host)
				index = len(data.Hosts) - 1
				added++
			}
			saved := &data.Hosts[index]
			if protocol == storage.ProtocolSSH {
				if path := get("PublicKeyFile"); saved.KeyID == nil && path != "" {
					keyID, created, err := importPuttyKey(store, data, path)
					if err != nil {
						skippedKeys = append(skippedKeys, fmt.Errorf("a PuTTY key was skipped: %w", err))
					} else {
						saved.KeyID = &keyID
						if created {
							writtenKeys = append(writtenKeys, keyID)
						}
					}
				}
				for _, rule := range puttyForwards(get("PortForwardings"), *saved) {
					duplicate := slices.ContainsFunc(data.Rules, func(existing storage.Rule) bool {
						return existing.HostID == rule.HostID && existing.Kind == rule.Kind &&
							existing.BindPort == rule.BindPort && existing.DestHost == rule.DestHost && existing.DestPort == rule.DestPort
					})
					if !duplicate {
						data.Rules = append(data.Rules, rule)
					}
				}
			}
		}
		return nil
	})
	if err != nil {
		for _, id := range writtenKeys {
			if path, pathErr := store.KeyPath(id); pathErr == nil {
				_ = os.Remove(path)
			}
		}
		return 0, err
	}
	if len(skippedKeys) != 0 {
		return added, fmt.Errorf("imported %d hosts, some keys could not be imported: %w", added, errors.Join(skippedKeys...))
	}
	return added, nil
}

func importPuttyKey(store *storage.Store, data *storage.Data, path string) (id string, created bool, err error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", false, errors.New("key file is unavailable")
	}
	file, err := os.Open(path)
	if err != nil {
		return "", false, errors.New("key file is unavailable")
	}
	defer file.Close()
	const maxKeySize = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(file, maxKeySize+1))
	if err != nil || len(raw) > maxKeySize {
		return "", false, errors.New("key file could not be read")
	}
	key, err := DecodeKey(raw)
	if err != nil {
		return "", false, err
	}
	for _, existing := range data.Keys {
		path, err := store.KeyPath(existing.ID)
		if err != nil {
			continue
		}
		contents, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if bytes.Equal(contents, key.private) {
			return existing.ID, false, nil
		}
		if !key.locked && (existing.Public == key.Public || strings.HasPrefix(existing.Public, key.Public+" ")) {
			saved, err := DecodeKey(contents)
			if err == nil && !saved.locked && saved.Public == key.Public {
				return existing.ID, false, nil
			}
		}
	}
	id = storage.NewRecordID()
	if err := store.WriteKey(id, key.private); err != nil {
		return "", false, errors.New("key file could not be saved")
	}
	label := filepath.Base(path)
	label = strings.TrimSuffix(label, filepath.Ext(label))
	if label == "" {
		label = "PuTTY key"
	}
	kind := key.algorithm
	if key.locked {
		kind = "Locked key"
	}
	data.Keys = append(data.Keys, storage.KeyEntry{ID: id, Label: label, Kind: kind, Public: key.Public})
	return id, true, nil
}

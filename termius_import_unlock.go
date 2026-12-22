package main

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/nacl/secretbox"
)

var errTermiusLocked = errors.New("could not unlock protected Termius records")
var errTermiusKeyUnavailable = errors.New("the Termius local key is unavailable in the system keychain")

func isTermiusSealed(value string) bool {
	if len(value) < 56 || !strings.HasPrefix(value, "BA") {
		return false
	}
	var marker [3]byte
	_, err := base64.StdEncoding.Decode(marker[:], []byte(value[:4]))
	return err == nil && marker[0] == 4 && marker[1] == 1
}

type termiusUnlocker struct {
	loadKey   func() ([]byte, error)
	key       [32]byte
	keyLoaded bool
}

func (u *termiusUnlocker) open(value string) (string, error) {
	if !isTermiusSealed(value) {
		return value, nil
	}
	if !u.keyLoaded {
		keyText, err := u.loadKey()
		if err != nil {
			return "", fmt.Errorf("%w: %w", errTermiusLocked, err)
		}
		defer clear(keyText)
		keyText = bytes.TrimSpace(keyText)
		if len(keyText) != base64.StdEncoding.EncodedLen(len(u.key)) {
			return "", errTermiusLocked
		}
		n, err := base64.StdEncoding.Decode(u.key[:], keyText)
		if err != nil || n != len(u.key) {
			return "", errTermiusLocked
		}
		u.keyLoaded = true
	}
	sealed, err := base64.StdEncoding.DecodeString(value)
	const nonceStart, nonceEnd = 2, 26
	if err != nil || len(sealed) < nonceEnd+secretbox.Overhead {
		return "", errTermiusLocked
	}
	defer clear(sealed)
	nonce := [24]byte(sealed[nonceStart:nonceEnd])
	opened, valid := secretbox.Open(nil, sealed[nonceEnd:], &nonce, &u.key)
	defer clear(opened)
	if !valid || !utf8.Valid(opened) {
		return "", errTermiusLocked
	}
	return string(opened), nil
}

func termiusUnlockRecords(records termiusRecords, includeSecrets bool, loadKey func() ([]byte, error)) error {
	fields := map[string][]string{
		"hosts": {"address", "label"}, "groups": {"label"}, "tags": {"label"}, "tag_hosts": {},
		"snippets": {"label", "script"}, "snippets_packages": {"label"}, "ssh_identities": {"label", "username"},
		"ssh_configs": {"charset", "port"}, "telnet_configs": {"charset", "port"}, "ssh_config_identities": {},
		"pf_rules":    {"label", "pf_type", "bound_address", "hostname", "local_port", "remote_port"},
		"known_hosts": {"hostnames", "key"},
	}
	if includeSecrets {
		fields["keys"] = []string{"private_key", "passphrase", "public_key", "label"}
		fields["ssh_identities"] = append(fields["ssh_identities"], "password")
	}
	unlocker := termiusUnlocker{loadKey: loadKey}
	defer clear(unlocker.key[:])
	for collection, names := range fields {
		for _, record := range records[collection] {
			if record == nil {
				continue
			}
			status, err := unlocker.open(record.text("status"))
			if err != nil {
				return err
			}
			if status != "" {
				record["status"] = status
			}
			if strings.Contains(strings.ToLower(status), "delete") {
				continue
			}
			for _, name := range names {
				if value := record.text(name); isTermiusSealed(value) {
					opened, err := unlocker.open(value)
					if err != nil {
						return err
					}
					record[name] = opened
				}
			}
		}
	}
	return nil
}

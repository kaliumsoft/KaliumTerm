package credential

import (
	"errors"
	"fmt"
	"log"
	"unicode/utf8"
)

// The app was called KryoTerm, then KyroTerm, and credentials saved then use
// that service name. Get moves each one to the current name the first time it
// reads it.
const credentialService = "kaliumterm"

// legacyCredentialServices is ordered newest first.
var legacyCredentialServices = []string{"kyroterm", "kryoterm"}

// readCredential and writeCredential are replaced in tests.
var readCredential, writeCredential = readNativeCredential, writeNativeCredential

var errCredentialNotFound = errors.New("saved credential not found")
var ErrTermiusKeyUnavailable = errors.New("the Termius local key is unavailable in the system keychain")

func validCredentialID(id string) bool {
	if len(id) == 0 || len(id) > 256 {
		return false
	}
	for _, character := range id {
		if !(character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z' ||
			character >= '0' && character <= '9' || character == '_' || character == '-' || character == '.') {
			return false
		}
	}
	return true
}

func Get(id string) (string, error) {
	if !validCredentialID(id) {
		return "", errors.New("invalid credential ID")
	}
	value, err := readCredential(credentialService, id)
	if !errors.Is(err, errCredentialNotFound) {
		return value, err
	}
	return moveLegacyCredential(id)
}

func moveLegacyCredential(id string) (string, error) {
	for _, legacy := range legacyCredentialServices {
		value, err := readCredential(legacy, id)
		if errors.Is(err, errCredentialNotFound) {
			continue
		}
		if err != nil || value == "" {
			return value, err
		}
		// A save or removal elsewhere may have happened since the first read.
		if current, err := readCredential(credentialService, id); !errors.Is(err, errCredentialNotFound) {
			return current, err
		}
		if err := writeCredential(credentialService, id, value); err != nil {
			return "", fmt.Errorf("move saved credential to KaliumTerm: %w", err)
		}
		// The new entry now shadows the old one, and Set clears it later.
		if err := writeCredential(legacy, id, ""); err != nil {
			log.Printf("remove credential %s under the old name: %v", id, err)
		}
		return value, nil
	}
	// Another process, such as an askpass helper, may have just moved it.
	return readCredential(credentialService, id)
}

// An empty value removes the credential. Nothing is written to app data.
func Set(id, value string) error {
	if !validCredentialID(id) {
		return errors.New("invalid credential ID")
	}
	if !utf8.ValidString(value) {
		return errors.New("credential must be valid UTF-8")
	}
	if err := writeCredential(credentialService, id, value); err != nil {
		return err
	}
	// The old entries are superseded. After a removal they must go too, or one
	// would come back. After a save the new entry shadows them, so failure only logs.
	var failed error
	for _, legacy := range legacyCredentialServices {
		if err := writeCredential(legacy, id, ""); err != nil {
			if value == "" {
				failed = errors.Join(failed, fmt.Errorf("remove saved credential under the old name: %w", err))
				continue
			}
			log.Printf("remove credential %s under the old name: %v", id, err)
		}
	}
	return failed
}

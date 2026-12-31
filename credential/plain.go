package credential

import (
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync/atomic"

	"kaliumterm/i18n"
	"kaliumterm/privatefile"
)

// PlainDir is the folder where secrets are saved in plain text when this
// system has no password tool. Empty means there is no such fallback.
var PlainDir string

var plainSaves atomic.Int64

// PlainSaves counts the secrets saved in plain text, so that the UI can tell
// whether an action saved one and warn.
func PlainSaves() int64 { return plainSaves.Load() }

// PlainWarning tells the user where plain text secrets are.
func PlainWarning() string {
	message := i18n.T("Saved in plain text, not encrypted, in %s.", plainFolder())
	if runtime.GOOS == "linux" {
		message += i18n.T(" Install secret-tool (package libsecret-tools), then save the password again to keep it in the system keyring.")
	}
	return message
}

// plainFolder holds one file per secret, so that a bad one affects only itself.
func plainFolder() string { return filepath.Join(PlainDir, "secrets") }

// The suffix keeps the IDs "." and ".." inside the folder.
func plainPath(id string) string { return filepath.Join(plainFolder(), id+".secret") }

// unavailable reports that there is no password tool at all, as opposed to one
// that failed, such as on a locked keyring.
func unavailable(err error) bool {
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, errCredentialUnavailable)
}

func readPlain(id string) (string, bool, error) {
	if PlainDir == "" {
		return "", false, nil
	}
	raw, err := os.ReadFile(plainPath(id))
	if errors.Is(err, fs.ErrNotExist) {
		return "", false, nil
	}
	if err != nil {
		return "", false, fmt.Errorf(i18n.T("read saved password: %w"), err)
	}
	return string(raw), true, nil
}

// writePlain saves a secret in its plain text file, or removes it when value
// is empty.
func writePlain(id, value string) error {
	if PlainDir == "" {
		return nil
	}
	if value == "" {
		if err := os.Remove(plainPath(id)); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(plainFolder(), 0o700); err != nil {
		return err
	}
	file, err := os.CreateTemp(plainFolder(), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	defer file.Close()
	if err := privatefile.RestrictToOwner(file.Name()); err != nil {
		return err
	}
	if _, err := file.WriteString(value); err != nil {
		return err
	}
	if err := file.Sync(); err != nil {
		return err
	}
	if err := file.Close(); err != nil {
		return err
	}
	if err := os.Rename(file.Name(), plainPath(id)); err != nil {
		return err
	}
	plainSaves.Add(1)
	log.Printf("no password tool: credential %s: %s", id, PlainWarning())
	return nil
}

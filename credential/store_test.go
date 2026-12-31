package credential

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"testing"

	"kaliumterm/storage"
)

func TestCredentialRejectsInvalidInput(t *testing.T) {
	for _, id := range []string{"", "folder/path", "user@example.com", "with spaces", "\x00"} {
		if _, err := Get(id); err == nil {
			t.Errorf("accepted invalid credential ID %q", id)
		}
	}
	if err := Set("credential-test", "\xff"); err == nil {
		t.Fatal("accepted invalid UTF-8")
	}
}

func TestNativeCredentialRoundTrip(t *testing.T) {
	if os.Getenv("KALIUMTERM_TEST_CREDENTIALS") != "1" {
		t.Skip("set KALIUMTERM_TEST_CREDENTIALS=1 to test with a temporary synthetic keychain entry")
	}
	id := "test-" + storage.NewRecordID()
	t.Cleanup(func() {
		if err := Set(id, ""); err != nil {
			t.Errorf("remove temporary credential: %v", err)
		}
	})
	if _, err := Get(id); !errors.Is(err, errCredentialNotFound) {
		t.Fatalf("read nonexistent credential: %v", err)
	}
	for _, fixture := range []string{"test-λ-🔐", "replacement with a newline\n"} {
		if err := Set(id, fixture); err != nil {
			t.Fatalf("save test credential: %v", err)
		}
		if actual, err := Get(id); err != nil || actual != fixture {
			t.Fatalf("test credential round trip failed: %v", err)
		}
	}
	if err := Set(id, ""); err != nil {
		t.Fatalf("delete test credential: %v", err)
	}
	if _, err := Get(id); !errors.Is(err, errCredentialNotFound) {
		t.Fatalf("read removed credential: %v", err)
	}
}

func TestCredentialMovesFromLegacyService(t *testing.T) {
	if os.Getenv("KALIUMTERM_TEST_CREDENTIALS") != "1" {
		t.Skip("set KALIUMTERM_TEST_CREDENTIALS=1 to test with a temporary synthetic keychain entry")
	}
	for _, legacy := range legacyCredentialServices {
		t.Run(legacy, func(t *testing.T) {
			id := "test-" + storage.NewRecordID()
			t.Cleanup(func() {
				if err := Set(id, ""); err != nil {
					t.Errorf("remove temporary credential: %v", err)
				}
			})
			if err := writeNativeCredential(legacy, id, "legacy-secret"); err != nil {
				t.Fatalf("save legacy credential: %v", err)
			}
			if value, err := Get(id); err != nil || value != "legacy-secret" {
				t.Fatalf("read legacy credential: %q, %v", value, err)
			}
			if value, err := readNativeCredential(credentialService, id); err != nil || value != "legacy-secret" {
				t.Fatalf("credential not moved to the new service: %q, %v", value, err)
			}
			if _, err := readNativeCredential(legacy, id); !errors.Is(err, errCredentialNotFound) {
				t.Fatalf("legacy credential not removed: %v", err)
			}
			// A legacy entry left beside a newer one must not return after a removal.
			if err := writeNativeCredential(legacy, id, "stale"); err != nil {
				t.Fatalf("save stale legacy credential: %v", err)
			}
			if err := Set(id, ""); err != nil {
				t.Fatalf("remove credential: %v", err)
			}
			if _, err := Get(id); !errors.Is(err, errCredentialNotFound) {
				t.Fatalf("removed credential came back: %v", err)
			}
		})
	}
}

// fakeKeychain replaces the system keychain with a map from service and ID to
// value, and returns it. Services in broken fail every call.
func fakeKeychain(t *testing.T, broken map[string]error) map[string]string {
	entries := map[string]string{}
	oldRead, oldWrite := readCredential, writeCredential
	t.Cleanup(func() { readCredential, writeCredential = oldRead, oldWrite })
	readCredential = func(service, id string) (string, error) {
		if err := broken[service]; err != nil {
			return "", err
		}
		value, ok := entries[service+"/"+id]
		if !ok {
			return "", errCredentialNotFound
		}
		return value, nil
	}
	writeCredential = func(service, id, value string) error {
		if err := broken[service]; err != nil {
			return err
		}
		if value == "" {
			delete(entries, service+"/"+id)
		} else {
			entries[service+"/"+id] = value
		}
		return nil
	}
	return entries
}

func TestCredentialMigration(t *testing.T) {
	for _, legacy := range []string{"kyroterm", "kryoterm"} {
		entries := fakeKeychain(t, nil)
		entries[legacy+"/a"] = "secret"
		if value, err := Get("a"); err != nil || value != "secret" || len(entries) != 1 || entries["kaliumterm/a"] != "secret" {
			t.Errorf("%s: %q, %v, %v", legacy, value, err, entries)
		}
	}
	entries := fakeKeychain(t, nil)
	entries["kyroterm/a"], entries["kryoterm/a"] = "newer", "older"
	if value, err := Get("a"); err != nil || value != "newer" {
		t.Errorf("both old names: %q, %v", value, err)
	}
	entries["kyroterm/a"] = "newer"
	if err := Set("a", ""); err != nil || len(entries) != 0 {
		t.Errorf("removal: %v, left %v", err, entries)
	}

	broken := errors.New("locked")
	entries = fakeKeychain(t, map[string]error{"kyroterm": broken})
	entries["kryoterm/a"] = "older"
	if value, err := Get("a"); !errors.Is(err, broken) || value != "" {
		t.Errorf("read error skipped: %q, %v", value, err)
	}
	if err := Set("a", "new"); err != nil || entries["kryoterm/a"] != "" {
		t.Errorf("save: %v, %v", err, entries)
	}
	entries["kryoterm/a"] = "older"
	if err := Set("a", ""); !errors.Is(err, broken) || len(entries) != 0 {
		t.Errorf("removal with a failing old name: %v, %v", err, entries)
	}
}

func TestCredentialPlainTextWithoutPasswordTool(t *testing.T) {
	PlainDir = t.TempDir()
	t.Cleanup(func() { PlainDir = "" })
	missing := fmt.Errorf("requires secret-tool: %w", exec.ErrNotFound)
	fakeKeychain(t, map[string]error{"kaliumterm": missing})
	saves := PlainSaves()
	if err := Set("a", "secret"); err != nil || PlainSaves() != saves+1 {
		t.Fatalf("save: %v", err)
	}
	if info, err := os.Stat(plainPath("a")); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0o600) {
		t.Fatalf("file: %v, %v", info, err)
	}
	if value, err := Get("a"); err != nil || value != "secret" {
		t.Fatalf("read: %q, %v", value, err)
	}
	// A working keyring without the entry falls back to the file too.
	entries := fakeKeychain(t, nil)
	if value, err := Get("a"); err != nil || value != "secret" {
		t.Fatalf("read after installing the tool: %q, %v", value, err)
	}
	if err := Set("a", "new"); err != nil || entries["kaliumterm/a"] != "new" {
		t.Fatalf("keyring save: %v", err)
	}
	if _, ok, err := readPlain("a"); ok || err != nil {
		t.Fatalf("plain text copy kept: %v", err)
	}
	fakeKeychain(t, map[string]error{"kaliumterm": missing})
	if err := Set("a", "secret"); err != nil {
		t.Fatal(err)
	}
	if err := Set("a", ""); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := Get("a"); !errors.Is(err, errCredentialNotFound) {
		t.Fatalf("read removed: %v", err)
	}

	locked := errors.New("locked")
	fakeKeychain(t, map[string]error{"kaliumterm": locked})
	if err := Set("a", "secret"); !errors.Is(err, locked) {
		t.Fatalf("locked keyring: %v", err)
	}
	if _, ok, err := readPlain("a"); ok || err != nil {
		t.Fatalf("locked keyring wrote plain text: %v", err)
	}
}

func TestCredentialPlainEntryIsNewerThanKeyring(t *testing.T) {
	PlainDir = t.TempDir()
	t.Cleanup(func() { PlainDir = "" })
	entries := fakeKeychain(t, nil)
	entries["kaliumterm/a"] = "old"
	if err := writePlain("a", "new"); err != nil {
		t.Fatal(err)
	}
	if value, err := Get("a"); err != nil || value != "new" {
		t.Fatalf("read: %q, %v", value, err)
	}
	// A folder that is not empty can be neither read nor removed.
	if err := errors.Join(os.Remove(plainPath("a")), os.MkdirAll(plainPath("a")+"/x", 0o700)); err != nil {
		t.Fatal(err)
	}
	entries["kaliumterm/b"] = "other"
	if value, err := Get("b"); err != nil || value != "other" {
		t.Fatalf("another password affected: %q, %v", value, err)
	}
	if _, err := Get("a"); err == nil {
		t.Fatal("unreadable plain text file not reported")
	}
	if err := Set("a", "newer"); err == nil {
		t.Fatal("failed removal of the plain text entry not reported")
	}
}

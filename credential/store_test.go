package credential

import (
	"errors"
	"os"
	"testing"

	"kyroterm/storage"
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
	if os.Getenv("KYROTERM_TEST_CREDENTIALS") != "1" {
		t.Skip("set KYROTERM_TEST_CREDENTIALS=1 to test with a temporary synthetic keychain entry")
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
	if os.Getenv("KYROTERM_TEST_CREDENTIALS") != "1" {
		t.Skip("set KYROTERM_TEST_CREDENTIALS=1 to test with a temporary synthetic keychain entry")
	}
	id := "test-" + storage.NewRecordID()
	t.Cleanup(func() {
		writeNativeCredential(legacyCredentialService, id, "")
		if err := Set(id, ""); err != nil {
			t.Errorf("remove temporary credential: %v", err)
		}
	})
	if err := writeNativeCredential(legacyCredentialService, id, "legacy-secret"); err != nil {
		t.Fatalf("save legacy credential: %v", err)
	}
	if value, err := Get(id); err != nil || value != "legacy-secret" {
		t.Fatalf("read legacy credential: %q, %v", value, err)
	}
	if value, err := readNativeCredential(credentialService, id); err != nil || value != "legacy-secret" {
		t.Fatalf("credential not moved to the new service: %q, %v", value, err)
	}
	if _, err := readNativeCredential(legacyCredentialService, id); !errors.Is(err, errCredentialNotFound) {
		t.Fatalf("legacy credential not removed: %v", err)
	}
	// A legacy entry left beside a newer one must not return after a removal.
	if err := writeNativeCredential(legacyCredentialService, id, "stale"); err != nil {
		t.Fatalf("save stale legacy credential: %v", err)
	}
	if err := Set(id, ""); err != nil {
		t.Fatalf("remove credential: %v", err)
	}
	if _, err := Get(id); !errors.Is(err, errCredentialNotFound) {
		t.Fatalf("removed credential came back: %v", err)
	}
}

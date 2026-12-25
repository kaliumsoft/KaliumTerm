package termius

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"kaliumterm/storage"
)

func TestTermiusImportReadsFewCredentials(t *testing.T) {
	dir := t.TempDir()
	calls := filepath.Join(dir, "calls")
	if err := os.WriteFile(filepath.Join(dir, "secret-tool"), []byte("#!/bin/sh\necho x >> '"+calls+"'\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	records := termiusRecords{}
	for i := range 10 {
		records["ssh_identities"] = append(records["ssh_identities"], termiusRecord{"local_id": int64(i), "label": strconv.Itoa(i), "username": "me"})
	}
	if added, err := importTermiusLibrary(store, termiusIndexRecords(records), false); err != nil || added != 10 {
		t.Fatalf("added %d, %v", added, err)
	}
	if raw, _ := os.ReadFile(calls); len(raw) != 0 {
		t.Fatalf("read the keyring %d times for identities with other names", len(raw)/2)
	}
}

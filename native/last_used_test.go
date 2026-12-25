package native

import (
	"testing"
	"time"

	"kaliumterm/storage"
)

func TestTargetAddress(t *testing.T) {
	for target, want := range map[string]string{
		"user@host":               "host",
		"user@[2001:db8::1]:2222": "2001:db8::1",
		"host:22":                 "host",
		"10.0.0.1":                "10.0.0.1",
		"[2001:db8::1]":           "2001:db8::1",
	} {
		if got := targetAddress(target); got != want {
			t.Errorf("targetAddress(%q) = %q, want %q", target, got, want)
		}
	}
}

// A session to 210.0.0.1 must not count for the host at 10.0.0.1.
func TestLastUsedMatchesWholeAddress(t *testing.T) {
	at := time.Date(2026, 5, 1, 9, 0, 0, 0, time.UTC).Format(time.RFC3339)
	data := storage.Data{
		Hosts: []storage.Host{{ID: "a", Label: "web", Address: "10.0.0.1"}, {ID: "b", Label: "web2", Address: "210.0.0.1"}},
		Logs:  []storage.LogEntry{{Title: "web", Target: "root@210.0.0.1", Started: at}},
	}
	last := lastUsed(data, nil)
	if !last["a"].IsZero() {
		t.Fatalf("10.0.0.1 got a last-used time from 210.0.0.1: %v", last["a"])
	}
}

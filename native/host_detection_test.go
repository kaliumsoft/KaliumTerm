package native

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"kaliumterm/storage"
)

func TestDetectHostOS(t *testing.T) {
	for _, test := range []struct{ banner, want string }{
		{"Welcome to Ubuntu 22.04.4 LTS (GNU/Linux 5.15.0-105-generic x86_64)", "ubuntu"},
		{"Linux nas 6.1.0-18-amd64 #1 SMP PREEMPT_DYNAMIC Debian 6.1.76-1 (2024-02-01) x86_64\r\n\r\nThe programs included with the Debian GNU/Linux system are free software", "debian"},
		{"Linux raspberrypi 6.1.21-v8+ #1642 SMP PREEMPT\r\nThe programs included with the Debian GNU/Linux system", "raspberry"},
		{"Linux pve 6.8.4-2-pve #1 SMP PREEMPT_DYNAMIC PMX 6.8.4-2 (proxmox)\r\nDebian GNU/Linux", "proxmox"},
		{"Last login: Mon Dec  8 10:00:00 2026\r\nFreeBSD 14.0-RELEASE (GENERIC) #0", "freebsd"},
		{"Microsoft Windows [Version 10.0.20348.2340]\r\n(c) Microsoft Corporation.", "windows"},
		{"Welcome to Alpine!\r\nThe Alpine Wiki contains a large amount of how-to guides", "alpine"},
		{"BusyBox v1.36.1 (2024-01-01) built-in shell (ash)\r\n OpenWrt 23.05.2", "openwrt"},
		{"Linux box 6.6.0 #1 SMP x86_64 GNU/Linux", "linux"},
		{"Welcome to Arch Linux ARM\r\n", "arch"},
		{"Last login: Mon Dec  8 10:00:00 2026 from 10.0.0.2\r\n[me@archlinux ~]$ ", "arch"},
		{"Linux box 6.12.4-arch1-1 #1 SMP PREEMPT_DYNAMIC x86_64 GNU/Linux", "arch"},
		{"Linux box 6.12.4-1-MANJARO #1 SMP PREEMPT_DYNAMIC x86_64 GNU/Linux", "manjaro"},
		{"see /usr/share/doc/search-architecture", ""},
		{"Last login: Mon Dec  8 10:00:00 2026 from 10.0.0.2\r\n$ ", ""},
		{"kalimba", ""},
		{strings.Repeat(" ", bannerLimit) + "Ubuntu", ""},
	} {
		if got := detectHostOS([]byte(test.banner)); got != test.want {
			t.Errorf("%q: %q, want %q", test.banner[:min(40, len(test.banner))], got, test.want)
		}
	}
	for _, system := range hostSystems {
		if system.Monogram == "" || system.Label == "" || !strings.HasPrefix(system.Color, "#") {
			t.Errorf("system %+v", system)
		}
	}
	if unsupported := serverIcon.Unsupported(); len(unsupported) > 0 {
		t.Errorf("server icon uses %v", unsupported)
	}
}

func TestSetHostOS(t *testing.T) {
	dir := t.TempDir()
	store, err := storage.OpenStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	data, err := w.saveCollection("hosts", []byte(`{"label":"a","address":"a.test"}`))
	if err != nil {
		t.Fatal(err)
	}
	id := data.Hosts[0].ID
	if _, err := w.setHostOS(id, "plan9", false); err == nil {
		t.Fatal("accepted an unknown system")
	}
	if _, err := w.setHostOS("missing", "ubuntu", false); err == nil {
		t.Fatal("accepted an unknown host")
	}
	if systems, err := w.setHostOS(id, "debian", false); err != nil || systems[id] != (hostOSRecord{OS: "debian"}) {
		t.Fatalf("detected: %+v, %v", systems, err)
	}
	if systems, _ := w.setHostOS(id, "ubuntu", true); systems[id] != (hostOSRecord{OS: "ubuntu", Chosen: true}) {
		t.Fatalf("chosen: %+v", systems)
	}
	if systems, _ := w.setHostOS(id, "debian", false); systems[id].OS != "ubuntu" {
		t.Fatal("detection replaced the chosen system")
	}
	if systems, _ := w.setHostOS(id, "", true); len(systems) != 0 {
		t.Fatalf("automatic again: %+v", systems)
	}
	if _, err := w.setHostOS(id, "alpine", false); err != nil {
		t.Fatal(err)
	}
	if got := w.hostSystemsSaved()[id]; got.OS != "alpine" {
		t.Fatalf("read back %+v", got)
	}
	// The systems are a file beside the saved data, which keeps its format.
	if _, err := os.Stat(filepath.Join(dir, hostOSFile)); err != nil {
		t.Fatal(err)
	}
	if raw, _ := os.ReadFile(filepath.Join(dir, "data.json")); strings.Contains(string(raw), "alpine") {
		t.Fatal("the system went into the saved data")
	}
}

func TestSessionBanner(t *testing.T) {
	s := &session{output: []byte("Welcome to Ubuntu")}
	if got := string(s.banner()); got != "Welcome to Ubuntu" {
		t.Fatal(got)
	}
	s.offset = 1
	if s.banner() != nil {
		t.Fatal("banner of a session whose start was dropped")
	}
}

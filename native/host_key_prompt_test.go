package native

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"kaliumterm/storage"
)

func TestDetectHostKeyProblem(t *testing.T) {
	for _, test := range []struct {
		name, output string
		found        bool
		want         hostKeyProblem
	}{
		{"unknown", "No ED25519 host key is known for 192.168.98.107 and you have requested strict checking.\r\nHost key verification failed.\r\n\nConnection ended: terminal process exit status 255\n",
			true, hostKeyProblem{Host: "192.168.98.107", Port: 22}},
		{"unknown on a port", "No ECDSA host key is known for [box.example.test]:2222 and you have requested strict checking.\r\nHost key verification failed.\r\n",
			true, hostKeyProblem{Host: "box.example.test", Port: 2222}},
		{"changed", "@@@@@\r\n@    WARNING: REMOTE HOST IDENTIFICATION HAS CHANGED!     @\r\n" +
			"The fingerprint for the ED25519 key sent by the remote host is\r\nSHA256:AbCdEf0123456789+/abcdefABCDEF0123456789xyz.\r\n" +
			"Host key for 10.0.0.5 has changed and you have requested strict checking.\r\nHost key verification failed.\r\n",
			true, hostKeyProblem{Host: "10.0.0.5", Port: 22, Changed: true, KeyType: "ED25519", Fingerprint: "SHA256:AbCdEf0123456789+/abcdefABCDEF0123456789xyz"}},
		{"other failure", "ssh: connect to host 10.0.0.5 port 22: Connection refused\r\n", false, hostKeyProblem{}},
		{"no verification failure", "No ED25519 host key is known for 10.0.0.5 and you have requested strict checking.\r\n", false, hostKeyProblem{}},
		{"bad host", "No ED25519 host key is known for -oProxy=x and you have requested strict checking.\r\nHost key verification failed.\r\n", false, hostKeyProblem{}},
	} {
		got, found := detectHostKeyProblem([]byte(test.output))
		if found != test.found || got != test.want {
			t.Errorf("%s: %+v, %v", test.name, got, found)
		}
	}
}

func TestKeysForProblem(t *testing.T) {
	keys := []scannedHostKey{
		{storage.KnownHost{Key: "ssh-ed25519 AAAA"}, "SHA256:one"},
		{storage.KnownHost{Key: "ecdsa-sha2-nistp256 AAAA"}, "SHA256:two"},
	}
	if got, err := keysForProblem(hostKeyProblem{}, keys); err != nil || len(got) != 2 {
		t.Fatalf("unknown host: %v, %v", got, err)
	}
	if got, err := keysForProblem(hostKeyProblem{Changed: true, Fingerprint: "SHA256:two"}, keys); err != nil || len(got) != 1 || got[0].Fingerprint != "SHA256:two" {
		t.Fatalf("changed host: %v, %v", got, err)
	}
	if _, err := keysForProblem(hostKeyProblem{Changed: true, Fingerprint: "SHA256:other"}, keys); err == nil {
		t.Fatal("offered keys the server did not send")
	}
}

func TestTrustHostKeys(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store, ctx: context.Background()}
	ed := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	rsa := "ssh-rsa AAAAB3NzaC1yc2EAAAADAQABAAABAQ=="
	other := storage.KnownHost{Host: "other.test", Port: 22, Key: ed}
	raw := []byte(`[{"host":"other.test","port":22,"key":"` + ed + `"},{"host":"box.test","port":2222,"key":"` + rsa + `"}]`)
	if _, err := w.saveCollection("known_hosts", raw); err != nil {
		t.Fatal(err)
	}
	if !w.savedHostKeys("box.test", 2222) || w.savedHostKeys("box.test", 22) {
		t.Fatal("saved keys not found by host and port")
	}
	scanned := []scannedHostKey{{storage.KnownHost{Host: "box.test", Port: 2222, Key: ed}, "SHA256:x"}}
	data, err := w.trustHostKeys("box.test", 2222, scanned, false)
	if err != nil || len(data.KnownHosts) != 3 {
		t.Fatalf("save: %+v, %v", data.KnownHosts, err)
	}
	if data, _ = w.trustHostKeys("box.test", 2222, scanned, false); len(data.KnownHosts) != 3 {
		t.Fatalf("saved a key twice: %+v", data.KnownHosts)
	}
	data, err = w.trustHostKeys("box.test", 2222, scanned, true)
	if err != nil || len(data.KnownHosts) != 2 || data.KnownHosts[0] != other ||
		data.KnownHosts[1] != (storage.KnownHost{Host: "box.test", Port: 2222, Key: ed}) {
		t.Fatalf("replace: %+v, %v", data.KnownHosts, err)
	}
}

func TestResolveSSHTargetsParsing(t *testing.T) {
	dump := "user marce\nhostname 192.168.98.107\nport 2222\nproxyjump admin@bastion:2200,ssh://[2001:db8::1]:23,gate\n"
	target, jumps, _, ok := parseSSHConfigDump(dump)
	if !ok || target != (hostPort{"192.168.98.107", 2222}) || len(jumps) != 3 {
		t.Fatalf("parse: %+v %v %v", target, jumps, ok)
	}
	if target, jumps, _, ok := parseSSHConfigDump("hostname example.com\nproxyjump none\n"); !ok || target.Port != 22 || jumps != nil {
		t.Fatalf("defaults: %+v %v %v", target, jumps, ok)
	}
	for dump, want := range map[string]bool{"hostname a\n": false, "hostname a\nproxycommand none\n": false,
		"hostname a\nproxycommand cloudflared access ssh\n": true, "hostname a\nproxyjump gate\n": true} {
		if _, _, proxied, _ := parseSSHConfigDump(dump); proxied != want {
			t.Errorf("proxied %v for %q", proxied, dump)
		}
	}
	if _, _, _, ok := parseSSHConfigDump("port 22\n"); ok {
		t.Fatal("a dump without a hostname resolved")
	}
	for jump, want := range map[string]hostPort{
		"admin@bastion:2200":     {"bastion", 2200},
		"ssh://[2001:db8::1]:23": {"2001:db8::1", 23},
		"gate":                   {"gate", 0},
		"[2001:db8::2]":          {"2001:db8::2", 0},
		"u@h@inner.example":      {"inner.example", 0},
	} {
		host, port := splitJumpHost(jump)
		if (hostPort{host, port}) != want {
			t.Errorf("splitJumpHost(%q) = %q %d, want %+v", jump, host, port, want)
		}
	}
}

func TestProblemMatchesTargets(t *testing.T) {
	targets := []hostPort{{"192.168.98.107", 22}, {"Bastion.Example", 2200}}
	for _, c := range []struct {
		problem hostKeyProblem
		want    bool
	}{
		{hostKeyProblem{Host: "192.168.98.107", Port: 22}, true},
		{hostKeyProblem{Host: "bastion.example", Port: 2200}, true},
		{hostKeyProblem{Host: "192.168.98.107", Port: 2222}, false},
		{hostKeyProblem{Host: "203.0.113.9", Port: 22}, false},
	} {
		if got := problemMatchesTargets(c.problem, targets); got != c.want {
			t.Errorf("%+v: got %v", c.problem, got)
		}
	}
	if problemMatchesTargets(hostKeyProblem{Host: "192.168.98.107", Port: 22}, nil) {
		t.Fatal("matched with no resolved targets")
	}
}

func TestSSHPathOptionReachesSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("OpenSSH is unavailable")
	}
	path := filepath.Join(t.TempDir(), "a%b$c d", "known_hosts")
	output, err := exec.Command("ssh", "-G", "-F", "none", "-o", "UserKnownHostsFile=\""+sshPathOption(path)+"\"", "box.test").Output()
	if err != nil {
		t.Fatal(err)
	}
	want := "userknownhostsfile " + filepath.ToSlash(path)
	if !strings.Contains(string(output), want+"\n") && !strings.Contains(string(output), want+"\r\n") {
		t.Fatalf("ssh reads another path than %q:\n%s", filepath.ToSlash(path), output)
	}
}

// The key of a host behind a ProxyCommand comes through that command, not
// from the machine this computer finds at the address.
func TestScanUsesProxyCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the test's ProxyCommand needs a Unix shell")
	}
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("ssh not installed")
	}
	dir := t.TempDir()
	config, used := filepath.Join(dir, "config"), filepath.Join(dir, "used")
	if err := os.WriteFile(config, []byte("Host inner\n HostName inner.invalid\n ProxyCommand echo > "+used+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: context.Background()}
	options := sessionOptions{Destination: "inner", sshArgs: []string{"-F", config}}
	_, _ = w.scanAsConnected(context.Background(), hostKeyProblem{Host: "inner.invalid", Port: 22}, options)
	if _, err := os.Stat(used); err != nil {
		t.Fatal("the scan did not go through the ProxyCommand")
	}
}

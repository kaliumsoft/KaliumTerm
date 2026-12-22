package main

import (
	"context"
	"errors"
	"net"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

func TestTelnetAutoReconnect(t *testing.T) {
	listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	address := listener.Addr().(*net.TCPAddr)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	w := &workspace{ctx: ctx, sessions: make(map[string]*session)}
	a := newNativeApp(w, errNoTerminal)
	tt := ui.NewTester(a.view, 1100, 700)
	defer tt.Close()
	info, err := w.createSession(sessionOptions{Protocol: "telnet", Address: address.IP.String(), Port: uint16(address.Port)})
	if err != nil {
		t.Fatal(err)
	}
	accept := func() *net.TCPConn {
		t.Helper()
		if err := listener.SetDeadline(time.Now().Add(2 * reconnectPause)); err != nil {
			t.Fatal(err)
		}
		peer, err := listener.AcceptTCP()
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = peer.Close() })
		return peer
	}
	reset := func(peer *net.TCPConn) {
		t.Helper()
		if err := peer.SetLinger(0); err != nil {
			t.Fatal(err)
		}
		if err := peer.Close(); err != nil {
			t.Fatal(err)
		}
	}
	peer := accept()
	var tab *tab
	a.update(func() {
		tab = a.register(info)
		a.show(info.ID)
	})
	tt.Frame()
	_ = listener.Close()
	reset(peer)
	waitFor(t, tt, "reconnect controls", func() bool { return tt.HasText("Stop reconnecting") })
	if !tt.HasText("Reconnecting…") || !tt.HasText("Waiting 2s between attempts") {
		t.Fatalf("reconnecting screen: %q", tt.Texts())
	}
	// Keep the listener down through an attempt before bringing it back.
	<-time.After(reconnectPause + 100*time.Millisecond)
	tt.Frame()
	if !tab.retrying.Peek() || tab.autoCloseSeconds.Peek() != 0 {
		t.Fatal("failed attempt ended retries")
	}
	listener, err = net.ListenTCP("tcp4", address)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	peer = accept()
	waitFor(t, tt, "reconnected tab", func() bool { return !tab.closed.Peek() && tab.info.ID != info.ID })
	if a.tab(info.ID) != tab || a.active.Peek() != tab.id || w.lookup(info.ID) != nil {
		t.Fatal("reconnecting replaced the tab or retained the ended session")
	}
	reset(peer)
	waitFor(t, tt, "reconnect controls after a second drop", func() bool { return tt.HasText("Stop reconnecting") })
	if err := tt.Click("Stop reconnecting"); err != nil {
		t.Fatal(err)
	}
	if tab.retrying.Peek() || !tt.HasText("Reconnect") {
		t.Fatal("stopping retries did not return to the ended session")
	}
	if err := listener.SetDeadline(time.Now().Add(reconnectPause + 100*time.Millisecond)); err != nil {
		t.Fatal(err)
	}
	if retry, err := listener.AcceptTCP(); err == nil {
		_ = retry.Close()
		t.Fatal("reconnected after user stopped retries")
	} else if !errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatal(err)
	}
	if err := tt.Click("Reconnect"); err != nil {
		t.Fatal(err)
	}
	peer = accept()
	if err := peer.Close(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, tt, "normal close countdown", func() bool { return tt.HasText("Closing in") })
	if tt.HasText("Stop reconnecting") {
		t.Fatal("clean Telnet close triggered retries")
	}
}

type testExitStatus int

func (s testExitStatus) ExitCode() int { return int(s) }
func (s testExitStatus) Error() string { return "exit status " + strconv.Itoa(int(s)) }

func TestSSHConnectionInterrupted(t *testing.T) {
	options := sessionOptions{Destination: "example.test", Protocol: "ssh"}
	for _, tc := range []struct {
		output string
		err    error
		retry  bool
	}{
		{"client_loop: send disconnect: Broken pipe\r\n", testExitStatus(255), true},
		{"ssh: connect to host example.test port 22: Connection refused\r\n", testExitStatus(255), true},
		{"Connection to example.test closed by remote host.\r\n", testExitStatus(255), true},
		{"Connection to example.test closed.\r\n", nil, false},
		{"Connection to example.test closed.\r\n", testExitStatus(255), false},
		{"Permission denied (publickey).\r\n", testExitStatus(255), false},
		{"Host key verification failed.\r\n", testExitStatus(255), false},
		{"Host key verification failed.\r\nConnection closed by UNKNOWN port 65535\r\n", testExitStatus(255), false},
	} {
		if got := connectionInterrupted(options, tc.err, []byte(tc.output)); got != tc.retry {
			t.Errorf("%q with %v: retry = %v, want %v", tc.output, tc.err, got, tc.retry)
		}
	}
}

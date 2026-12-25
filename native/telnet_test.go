package native

import (
	"bytes"
	"context"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"kaliumterm/storage"
)

func TestTelnetNegotiation(t *testing.T) {
	proto := telnetProtocol{termType: "VT100", rows: 24, cols: 80}
	packets := [][]byte{
		{telnetIAC, telnetWill},
		{telnetEcho, 'h', telnetIAC, telnetWill, telnetEcho},
		{'i', telnetIAC, telnetIAC, telnetIAC, telnetDo, telnetWindowSize},
		{telnetIAC, telnetSB, telnetTerminalType, 1, telnetIAC},
		{telnetSE, telnetIAC, telnetWill, 42, telnetIAC, telnetDo, 42},
	}
	var output, reply []byte
	for _, packet := range packets {
		display, response := proto.receive(packet)
		output = append(output, display...)
		reply = append(reply, response...)
	}
	if want := []byte{'h', 'i', telnetIAC}; !bytes.Equal(output, want) {
		t.Fatalf("display %v, want %v", output, want)
	}
	want := []byte{
		telnetIAC, telnetDo, telnetEcho,
		telnetIAC, telnetWill, telnetWindowSize,
		telnetIAC, telnetSB, telnetWindowSize, 0, 80, 0, 24, telnetIAC, telnetSE,
		telnetIAC, telnetSB, telnetTerminalType, 0, 'V', 'T', '1', '0', '0', telnetIAC, telnetSE,
		telnetIAC, telnetDont, 42, telnetIAC, telnetWont, 42,
	}
	if !bytes.Equal(reply, want) {
		t.Fatalf("reply %v, want %v", reply, want)
	}
	if !proto.theirs[telnetEcho] {
		t.Fatal("remote echo was not recorded")
	}
}

func TestTelnetLocalSession(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var screen bytes.Buffer
	writer, read, err := openTelnetWithOptions(ctx, listener.Addr().String(), &screen, telnetOptions{Password: "test-password"})
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	peer, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	if err := peer.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- read() }()
	checkWire := func(want []byte) {
		t.Helper()
		got := make([]byte, len(want))
		if _, err := io.ReadFull(peer, got); err != nil {
			t.Fatal(err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("wire %v, want %v", got, want)
		}
	}

	if _, err := writer.Write([]byte("one\r\ntwo\n\xff")); err != nil {
		t.Fatal(err)
	}
	checkWire([]byte("one\r\ntwo\r\n\xff\xff"))
	prompt := append([]byte{telnetIAC, telnetWill, telnetEcho, telnetIAC, telnetDo, telnetWindowSize}, []byte("Password: ")...)
	if _, err := peer.Write(prompt); err != nil {
		t.Fatal(err)
	}
	want := append([]byte{telnetIAC, telnetDo, telnetEcho, telnetIAC, telnetWill, telnetWindowSize,
		telnetIAC, telnetSB, telnetWindowSize, 0, 80, 0, 24, telnetIAC, telnetSE}, []byte("test-password\r\n")...)
	checkWire(want)
	if err := writer.(interface{ Resize(uint16, uint16) error }).Resize(43, 255); err != nil {
		t.Fatal(err)
	}
	checkWire([]byte{telnetIAC, telnetSB, telnetWindowSize, 0, telnetIAC, telnetIAC, 0, 43, telnetIAC, telnetSE})
	if _, err := writer.Write([]byte("hidden\n")); err != nil {
		t.Fatal(err)
	}
	checkWire([]byte("hidden\r\n"))
	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Telnet reader did not stop after cancellation")
	}
	if got, want := screen.String(), "one\r\ntwo\r\n\xffPassword: "; got != want {
		t.Fatalf("screen %q, want %q", got, want)
	}
}

func TestTelnetLinesAcrossWrites(t *testing.T) {
	afterCR := false
	got := string(telnetLines([]byte("ls\r"), &afterCR)) + string(telnetLines([]byte("\npwd\n"), &afterCR))
	if got != "ls\r\npwd\r\n" {
		t.Fatalf("got %q", got)
	}
}

func TestTelnetLoginAnswers(t *testing.T) {
	for _, tc := range []struct {
		name, user, secret, users, passwords string
		output, want                         []string
	}{
		{"login", "me", "pw", "", "", []string{"Welcome\r\nlog", "in: ", "me\r\nPassword: "}, []string{"", "me", "pw"}},
		{"extra prompts", "me", "pw", "Benutzer, id>", " Kennwort", []string{"Benutzer: ", "\r\nKENNWORT:"}, []string{"me", "pw"}},
		{"as written", "me", "", "id>", "", []string{"id:", "\r\nid> "}, []string{"", "me"}},
		{"refused", "me", "pw", "", "", []string{"login: ", "Password: ", "Bad login\r\nlogin: ", "Password: "}, []string{"me", "pw", "", ""}},
		{"password only", "me", "pw", "", "", []string{"Password: ", "user: "}, []string{"pw", ""}},
		{"no user saved", "", "pw", "", "", []string{"login: ", "me\r\nPassword: "}, []string{"", "pw"}},
		{"empty words", "me", "pw", ", ,", ",", []string{"hello", "\r\n: "}, []string{"", ""}},
		{"long banner", "me", "pw", "", "", []string{strings.Repeat("x", 1024), "login: "}, []string{"", ""}},
	} {
		c := &telnetConnection{user: tc.user, secret: tc.secret, userPrompts: telnetPrompts("login, username, user name, user", tc.users),
			passwordPrompts: telnetPrompts("password", tc.passwords)}
		for i, output := range tc.output {
			if got := c.answer([]byte(output)); got != tc.want[i] {
				t.Errorf("%s: %q answered %q, want %q", tc.name, output, got, tc.want[i])
			}
		}
	}
}

// The user name and prompts reach the server from the saved host and settings.
func TestTelnetSavedHostSendsUser(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(d *storage.Data) error {
		d.Settings.TelnetUserPrompts = "Benutzer"
		d.Hosts = append(d.Hosts, storage.Host{ID: "h1", Protocol: storage.ProtocolTelnet, Address: "127.0.0.1",
			Port: uint16(listener.Addr().(*net.TCPAddr).Port), Username: "me"})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	w := &workspace{ctx: ctx, store: store, sessions: make(map[string]*session)}
	defer func() { cancel(); w.waitSessions(5 * time.Second) }()
	if _, err := w.createSession(sessionOptions{HostID: "h1"}); err != nil {
		t.Fatal(err)
	}
	conn, err := listener.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := conn.Write([]byte("Benutzer: ")); err != nil {
		t.Fatal(err)
	}
	var got []byte
	for buf := make([]byte, 64); !strings.Contains(string(got), "me\r"); {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatalf("got %q, %v", got, err)
		}
		got = append(got, buf[:n]...)
	}
}

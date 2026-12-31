package native

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/storage"
)

// signOnRefuser asks for the sign-on values and refuses them with code 0004.
// It sends what the client answered.
func signOnRefuser(t *testing.T) (uint16, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	sent := make(chan []byte, 4)
	go func() {
		for {
			peer, err := listener.Accept()
			if err != nil {
				return
			}
			b := make([]byte, 1024)
			read := func() []byte {
				n, _ := peer.Read(b)
				return slices.Clone(b[:n])
			}
			peer.Write([]byte{255, 253, 39}) // DO NEW-ENVIRON
			read()
			peer.Write([]byte("\xff\xfa\x27\x01\x03IBMRSEED12345678\xff\xf0"))
			sent <- read()
			peer.Write([]byte{255, 251, 0})
			read()
			record := []byte{0, 0x2c, 0x12, 0xa0, 0x90, 0, 5, 0x60, 6, 0, 0x20, 0xc0, 0, 0x3d, 0, 0, 0xf0, 0xf0, 0xf0, 0xf4}
			record = append(record, bytes.Repeat([]byte{0x40}, 24)...)
			peer.Write(append(record, 255, 239))
			go func() { _, _ = io.Copy(io.Discard, peer); peer.Close() }()
		}
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port), sent
}

func TestAutoSignOn5250(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	saved := credentialGet
	t.Cleanup(func() { credentialGet = saved })
	credentialGet = func(string) (string, error) { return "Secret1", nil }

	port, sent := signOnRefuser(t)
	set := map[string]string{"protocol": "5250", "address": "127.0.0.1", "port": strconv.Itoa(int(port)), "username": "bob"}
	if off := save5250(t, w, record{}, set); off.mainframe.AutoSignOn {
		t.Fatal("not off by default")
	}
	set["auto_signon"], set["signon_menu"] = "true", "MAIN"
	options := save5250(t, w, record{}, set)
	options.keepAlive = time.Minute
	cfg, err := options.midrangeConfig("h:23")
	if err != nil || cfg.SignOn == nil || cfg.SignOn.PasswordLevel != 2 || cfg.SignOn.User != "bob" || cfg.SignOn.Password != "Secret1" ||
		cfg.SignOn.Menu != "MAIN" || cfg.KeepAlive != time.Minute {
		t.Fatalf("config: %v %+v", err, cfg.SignOn)
	}
	upper := options
	upper.mainframe.PasswordLevel = passwordUpper
	if cfg, err = upper.midrangeConfig("h:23"); err != nil || cfg.SignOn.PasswordLevel != 0 {
		t.Fatalf("level 0: %v", err)
	}
	upper.mainframe.PasswordLevel = "9"
	if _, err = upper.midrangeConfig("h:23"); err == nil {
		t.Fatal("an unknown level was guessed")
	}

	_, err = w.createSession(options)
	var refused *kalium5250.StartupError
	if !errors.Is(err, errSignOn) || !errors.As(err, &refused) || refused.Code != "0004" ||
		!strings.Contains(err.Error(), "0004") || strings.Contains(err.Error(), "Secret1") {
		t.Fatalf("refusal: %v", err)
	}
	if answer := <-sent; bytes.Contains(answer, []byte("Secret1")) || !bytes.Contains(answer, []byte("IBMSUBSPW")) {
		t.Fatalf("sent %q", answer)
	}
	if connectionInterrupted(options, io.ErrUnexpectedEOF, nil, false) {
		t.Fatal("reconnects, sending the password again")
	}

	credentialGet = func(string) (string, error) { return "", nil }
	if _, err := options.midrangeConfig("h:23"); err == nil {
		t.Fatal("no saved password")
	}
}

func TestMidrangeCodePages(t *testing.T) {
	for _, page := range midrangeCodePages {
		options := sessionOptions{mainframe: storage.Host{CodePage: page}}
		cfg, err := options.midrangeConfig("h:23")
		if want, _ := strconv.Atoi(page); err != nil || cfg.CCSID != want {
			t.Errorf("%s: %d %v", page, cfg.CCSID, err)
		}
	}
}

func TestMidrangeLoginUsesIdentityPassword(t *testing.T) {
	id := "i"
	identities := []storage.Identity{{ID: id, Username: "USER"}}
	for name, want := range map[string]string{"": id, "user": id, "other": "h"} {
		host := storage.Host{ID: "h", Username: name, IdentityID: &id}
		if _, secret := midrangeLogin(host, identities); secret != want {
			t.Errorf("host user %q: password of %q, want %q", name, secret, want)
		}
	}
}

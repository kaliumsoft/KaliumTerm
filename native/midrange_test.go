package native

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

// tn5250Listener serves one connection a screen with HELLO and one input field,
// then sends what the client types to the channel.
func tn5250Listener(t *testing.T) (uint16, <-chan []byte) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	typed := make(chan []byte, 1)
	go func() {
		peer, err := listener.Accept()
		if err != nil {
			return
		}
		defer peer.Close()
		data := []byte{
			0x04, 0x40, // clear unit
			0x04, 0x11, 0x00, 0x08, // write to display, unlocking
			0x11, 1, 2, 0xc8, 0xc5, 0xd3, 0xd3, 0xd6, // HELLO
			0x11, 6, 10, 0x1d, 0x40, 0x00, 0x24, 0, 5, // a field
			0x04, 0x52, 0, 0, // read MDT fields
		}
		record := []byte{0, byte(10 + len(data)), 0x12, 0xa0, 0, 0, 4, 0, 0, 3}
		record = append(append(record, data...), 255, 239)
		// Negotiate binary and EOR, then write the record.
		if _, err = peer.Write(append([]byte{255, 251, 0, 255, 251, 25}, record...)); err != nil {
			return
		}
		var got []byte
		b := make([]byte, 256)
		for !bytes.HasSuffix(got, []byte{0xc1, 0xc2, 255, 239}) { // AB
			n, err := peer.Read(b)
			if err != nil {
				return
			}
			got = append(got, b[:n]...)
		}
		typed <- got
		_, _ = io.Copy(io.Discard, peer)
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port), typed
}

func TestTN5250Session(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	port, typed := tn5250Listener(t)
	options, _, err := connectRequest("5250", "127.0.0.1", strconv.Itoa(int(port)))
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session)}
	info, err := w.createSession(options)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Interactive {
		t.Fatal("not interactive")
	}
	s := w.lookup(info.ID)
	view := s.attach()
	defer view.Close()
	var output strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(output.String(), "HELLO") {
		n, err := view.Read(buf)
		if err != nil {
			t.Fatalf("missing 5250 screen: %v, %q", err, output.String())
		}
		output.Write(buf[:n])
	}
	if err := s.writeInput([]byte("AB\r")); err != nil {
		t.Fatal(err)
	}
	select {
	case <-typed:
	case <-ctx.Done():
		t.Fatal("the host got no input")
	}
	if err := w.closeSession(info.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		t.Fatal("5250 session did not close")
	}
}

func TestSaved5250Host(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	var fields []editorField
	// A 3270 host turned into a 5250 one keeps no choice 5250 lacks.
	previous := record{"protocol": "3270", "model": "3", "code_page": "930", "start_tls": true}
	for _, spec := range collectionByKey("hosts").fields {
		f := newEditorField(&editorRequest{values: previous}, spec)
		switch spec.key {
		case "protocol":
			f.text.Set("5250")
		case "address":
			f.text.Set("localhost")
		case "lu_names":
			f.text.Set("DEV1")
		}
		fields = append(fields, f)
	}
	host, err := readEditor(previous, fields)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(host)
	if err != nil {
		t.Fatal(err)
	}
	data, err := w.saveCollection("hosts", raw)
	if err != nil {
		t.Fatal(err)
	}
	options := sessionOptions{HostID: data.Hosts[0].ID}
	if err := w.prepareSession(&options); err != nil || options.Protocol != "5250" || options.Address != "localhost" || options.Port != 992 || !options.StartTLS {
		t.Fatalf("5250 host: %v %+v", err, options)
	}
	cfg, err := options.midrangeConfig("localhost:992")
	if err != nil || cfg.Model != 0 || cfg.CCSID != 37 || cfg.DeviceName != "DEV1" || cfg.TLS == nil || cfg.TLS.InsecureSkipVerify {
		t.Fatalf("5250 config: %v %+v", err, cfg)
	}
	options.StartTLS = false
	options.Port, options.mainframe.Model, options.mainframe.CodePage = 23, "1", "1047"
	cfg, err = options.midrangeConfig("localhost:23")
	if err != nil || cfg.Model != 1 || cfg.CCSID != 1047 || cfg.TLS != nil {
		t.Fatalf("plain 5250 config: %v %+v", err, cfg)
	}
	if !slices.Contains(connectProtocols, "5250") {
		t.Fatal("5250 missing from Quick Connect")
	}
}

func TestTN5250Keypad(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	port, typed := tn5250Listener(t)
	w := &workspace{ctx: ctx, sessions: make(map[string]*session)}
	info, err := w.createSession(sessionOptions{Protocol: "5250", Address: "127.0.0.1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	sess := w.lookup(info.ID)
	t.Cleanup(func() {
		_ = w.closeSession(info.ID)
		<-sess.done
	})
	view := sess.attach()
	defer view.Close()
	var output strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(output.String(), "HELLO") {
		n, err := view.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		output.Write(buf[:n])
	}
	a := newNativeApp(w, nil)
	tt := ui.NewTester(a.view, 1100, 600)
	t.Cleanup(tt.Close)
	a.update(func() {
		a.registerWithSettings(sess.info, nil)
		a.show(sess.info.ID)
	})
	t.Cleanup(func() { _ = a.tab(sess.info.ID).term.Close() })
	for range 3 {
		tt.Frame()
	}
	area, _ := tt.Find("Session output")
	pad, ok := tt.Find("5250 keypad")
	if !ok || pad.H != 160 || area.H < 50 || pad.Y < area.Y+area.H || pad.Y+pad.H > 600 {
		t.Fatalf("keypad bounds %+v, terminal %+v", pad, area)
	}
	for _, name := range []string{"Command function 1", "Command function 24", "Program attention 3", "Field minus", "Print"} {
		button, ok := tt.AccessByRole(ui.RoleButton, name)
		if !ok || button.Bounds.Y+button.Bounds.H > 600 {
			t.Errorf("%s: %+v", name, button.Bounds)
		}
	}
	if err := sess.writeInput([]byte("AB")); err != nil {
		t.Fatal(err)
	}
	if err := tt.Click("Enter"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-typed:
	case <-ctx.Done():
		t.Fatal("the keypad sent nothing")
	}
}

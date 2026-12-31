package native

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	kalium5250 "github.com/kaliumsoft/Kalium5250"

	"kaliumterm/storage"
)

// save5250 saves a host through the editor's fields.
func save5250(t *testing.T, w *workspace, previous record, set map[string]string) sessionOptions {
	t.Helper()
	var fields []editorField
	for _, spec := range collectionByKey("hosts").fields {
		f := newEditorField(&editorRequest{values: previous}, spec)
		if value, ok := set[spec.key]; ok && (spec.key == "protocol" || spec.shown("5250")) {
			if spec.kind == "checkbox" {
				f.checked.Set(value == "true")
			} else {
				f.text.Set(value)
			}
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
	options := sessionOptions{HostID: data.Hosts[len(data.Hosts)-1].ID}
	if err := w.prepareSession(&options); err != nil {
		t.Fatal(err)
	}
	return options
}

func TestSaved5250Options(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	options := save5250(t, w, record{"protocol": "3270", "lu_names": "LU1, LU2", "model": "3"},
		map[string]string{"protocol": "5250", "address": "h", "port": "23", "start_tls": "true", "enhanced": "true", "code_page": "939"})
	cfg, err := options.midrangeConfig("h:23")
	if err != nil || cfg.DeviceName != "LU1" || !cfg.StartTLS || cfg.TLS == nil || !cfg.Enhanced || cfg.CCSID != 939 || cfg.CodePage != nil || cfg.Printer != nil {
		t.Fatalf("config: %v %+v", err, cfg)
	}
	options.mainframe.Model = "1"
	if _, err := options.midrangeConfig("h:23"); err == nil || !strings.Contains(err.Error(), "needs model 0") {
		t.Fatalf("DBCS with model 1: %v", err)
	}
	options.mainframe.PrinterFile, options.mainframe.PrinterTransform, options.mainframe.PrinterFont = "/p", "*HPII", "11"
	cfg, err = options.midrangeConfig("h:23") // the model is a display's
	if err != nil || cfg.Printer == nil || cfg.Printer.Transform != "*HPII" || cfg.Printer.Font != "11" {
		t.Fatalf("printer config: %v %+v", err, cfg.Printer)
	}
	if connectionInterrupted(options, kalium5250.ErrPrinterOutput, nil, false) || !connectionInterrupted(options, io.ErrUnexpectedEOF, nil, false) {
		t.Fatal("reconnect policy")
	}
	if off := save5250(t, w, record{}, map[string]string{"protocol": "5250", "address": "h"}); off.StartTLS || off.mainframe.Enhanced {
		t.Fatalf("not off by default: %+v", off)
	}
}

// A host that does not offer STARTTLS is refused, never used in the clear.
func TestTN5250StartTLSRequired(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	port, _ := tn5250Listener(t)
	w := &workspace{ctx: ctx, sessions: make(map[string]*session)}
	_, err := w.createSession(sessionOptions{Protocol: "5250", Address: "127.0.0.1", Port: port, StartTLS: true})
	if err == nil || !strings.Contains(err.Error(), "STARTTLS") {
		t.Fatalf("got %v", err)
	}
}

func TestQuickConnect5250StartTLS(t *testing.T) {
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session)}, nil)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() { a.openConnectAs("5250") })
	tt.Frame()
	if err := tt.Click("Use STARTTLS"); err != nil {
		t.Fatal(err)
	}
	if !a.connect.startTLS.Peek() {
		t.Fatal("not set")
	}
}

// tn5250Printer serves one printer session: the startup response with code,
// given in EBCDIC, then on success one job that prints HELLO.
func tn5250Printer(t *testing.T, code ...byte) uint16 {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	go func() {
		peer, err := listener.Accept()
		if err != nil {
			return
		}
		defer peer.Close()
		go func() { _, _ = io.Copy(io.Discard, peer) }()
		record := func(body ...byte) []byte {
			b := append([]byte{0, byte(4 + len(body)), 0x12, 0xa0}, body...)
			return append(b, 255, 239)
		}
		startup := append([]byte{0x90, 0, 5, 0x60, 0x06, 0, 0x20, 0xc0, 0, 0x3d, 0, 0}, code...)
		startup = append(startup, make([]byte, 35)...)
		out := append([]byte{255, 251, 0, 255, 251, 25}, record(startup...)...)
		if code[0] == 0xc9 { // I902
			job := []byte{1, 1, 0x0a, 0x18, 0, 1, 0, 0, 0, 0, 0, 0}
			out = append(out, record(append(job, 0xc8, 0xc5, 0xd3, 0xd3, 0xd6, 0x15)...)...)
			end := []byte{1, 1, 0x0a, 0x08, 0, 1, 0, 0, 0, 0, 0, 0, 0}
			out = append(out, record(end...)...)
		}
		if _, err := peer.Write(out); err == nil {
			<-t.Context().Done()
		}
	}()
	return uint16(listener.Addr().(*net.TCPAddr).Port)
}

func TestSaved5250Printer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	spool := filepath.Join(t.TempDir(), "print.txt")
	if err := os.WriteFile(spool, []byte("earlier\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	printer := func(code ...byte) sessionOptions {
		return save5250(t, w, record{}, map[string]string{"protocol": "5250", "address": "127.0.0.1", "printer_file": spool,
			"lu_names": "PRT01", "port": strconv.Itoa(int(tn5250Printer(t, code...)))})
	}

	options := printer(0xf8, 0xf9, 0xf0, 0xf2) // 8902
	_, err = w.createSession(options)
	var refused *kalium5250.StartupError
	if !errors.As(err, &refused) || !strings.Contains(err.Error(), "8902 (device not available)") {
		t.Fatalf("refusal: %v", err)
	}

	options = printer(0xc9, 0xf9, 0xf0, 0xf2) // I902
	info, err := w.createSession(options)
	if err != nil {
		t.Fatal(err)
	}
	if info.Interactive {
		t.Fatal("printer session is interactive")
	}
	s := w.lookup(info.ID)
	view := s.attach()
	defer view.Close()
	var output strings.Builder
	buf := make([]byte, 4096)
	for !strings.Contains(output.String(), "Job 1 completed") {
		n, err := view.Read(buf)
		if err != nil {
			t.Fatalf("no job: %v, %q", err, output.String())
		}
		output.Write(buf[:n])
	}
	if err := w.closeSession(info.ID); err != nil {
		t.Fatal(err)
	}
	select {
	case <-s.done:
	case <-ctx.Done():
		t.Fatal("printer session did not close")
	}
	if got, err := os.ReadFile(spool); err != nil || string(got) != "earlier\nHELLO\n" {
		t.Fatalf("spool: %v %q", err, got)
	}
}

func TestQuickConnect5250StartTLSUsesTelnetPort(t *testing.T) {
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session)}, nil)
	tt := ui.NewTester(a.view, 1100, 700)
	t.Cleanup(tt.Close)
	a.update(func() {
		a.openConnectAs("5250")
		a.connect.destination.Set("127.0.0.1")
	})
	tt.Frame()
	if err := tt.Click("Use STARTTLS"); err != nil {
		t.Fatal(err)
	}
	a.update(a.submitConnect)
	for range 500 {
		tt.Frame()
		if a.connect.problem.Peek() != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	// Nothing answers STARTTLS here: the error names the address dialled.
	if got := a.connect.problem.Peek(); !strings.Contains(got, "127.0.0.1:23") {
		t.Fatalf("dialled %q", got)
	}
}

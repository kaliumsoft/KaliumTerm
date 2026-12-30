package native

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestSaved3270Printer(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dir := t.TempDir()
	spool := filepath.Join(dir, "print.txt")
	if err := os.WriteFile(spool, []byte("earlier\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	// Erase/Write with start-print: HELLO, then end of medium ends the job.
	port := tn3270Listener(t, 0xf5, 8, 0xc8, 0xc5, 0xd3, 0xd3, 0xd6, 0x19)

	var fields []editorField
	for _, spec := range collectionByKey("hosts").fields {
		f := newEditorField(&editorRequest{values: record{}}, spec)
		switch spec.key {
		case "protocol":
			f.text.Set("3270")
		case "address":
			f.text.Set("127.0.0.1")
		case "port":
			if spec.shown("3270") {
				f.text.Set(strconv.Itoa(int(port)))
			}
		case "printer_file":
			f.text = ui.NewSignal(spool)
		case "printer_associate":
			f.checked.Set(false)
		}
		fields = append(fields, f)
	}
	value, err := readEditor(record{}, fields)
	if err != nil {
		t.Fatal(err)
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{ctx: ctx, sessions: make(map[string]*session), store: store}
	raw, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	data, err := w.saveCollection("hosts", raw)
	if err != nil || len(data.Hosts) != 1 {
		t.Fatalf("save: %v %+v", err, data.Hosts)
	}
	options := sessionOptions{HostID: data.Hosts[0].ID}
	if err := w.prepareSession(&options); err != nil {
		t.Fatal(err)
	}
	if cfg, err := options.mainframeConfig("h:1"); err != nil || cfg.Printer == nil || cfg.Printer.Associate {
		t.Fatalf("printer config: %v %+v", err, cfg.Printer)
	}
	associated := options
	associated.mainframe.PrinterAssociate = true
	if cfg, _ := associated.mainframeConfig("h:1"); !cfg.Printer.Associate {
		t.Fatal("association lost")
	}

	for _, path := range []string{dir, "relative.txt"} {
		if f, err := openSpool(path); err == nil {
			f.Close()
			t.Fatalf("opened %s", path)
		}
	}

	info, err := w.createSession(options)
	if err != nil {
		t.Fatal(err)
	}
	s := w.lookup(info.ID)
	if info.Interactive {
		t.Fatal("printer session is interactive")
	}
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
	if got, err := os.ReadFile(spool); err != nil || !strings.HasPrefix(string(got), "earlier\n") || !strings.Contains(string(got), "HELLO") {
		t.Fatalf("spool: %v %q", err, got)
	}
}

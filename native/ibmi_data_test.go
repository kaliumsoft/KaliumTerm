package native

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"kaliumterm/storage"
)

func TestIBMiInput(t *testing.T) {
	for source, want := range map[string]ibmiRequest{
		"qiws/qcustcdt":          {from: "QIWS/QCUSTCDT", member: "*FIRST"},
		" MYLIB/QRPGLESRC.PGM1 ": {from: "MYLIB/QRPGLESRC", member: "PGM1"},
	} {
		if got, err := memberRequest(source); err != nil || got != want {
			t.Errorf("%q: %+v %v", source, got, err)
		}
	}
	for _, source := range []string{"", "FILE", "LIB/", "LIB/FILE.", "L/F.M.X", "LIB/FILE) MBROPT(*ADD", "LIB/F' X", "A/B/C",
		"LIB/TOOLONGNAME", "LIB/FILE\r\nDELE x", `LIB/"Q"`, "1LIB/F", "LIB/*ALL"} {
		if _, err := memberRequest(source); err == nil {
			t.Errorf("member %q accepted", source)
		}
	}
	for _, query := range []string{
		"select * from qiws.qcustcdt", "SELECT 'it''s; -- not a comment' FROM SYSIBM.SYSDUMMY1;",
		"with a as (select 1 n from sysibm.sysdummy1)\nselect n from a", `select "UPDATE", 'delete' from t`,
	} {
		if _, err := queryRequest(query); err != nil {
			t.Errorf("%q: %v", query, err)
		}
	}
	for _, query := range []string{
		"", "delete from t", "drop table t", "call p()", "select 1 from t; drop table t", "select 1 from t;;",
		"select 1 from t) with data; drop table t", "select 1 from t) with no data", "select ((1) from t",
		"select 'open from t", "select 1 from t -- x", "select /* x */ 1 from t", "selectx from t",
		"select * from final table (insert into t values 1)", "select * from old table(delete from t)",
		"select qsys2.qcmdexc('DLTLIB X') from t", `select qsys2."QCMDEXC"('x') from t`, "select 'é' from t",
		"select 1 from t\x00", "select " + strings.Repeat("1,", maxIBMiSQL) + "1 from t",
	} {
		if _, err := queryRequest(query); err == nil {
			t.Errorf("query %q accepted", query)
		}
	}
	if got := clString("a' ) RUNSQL('x"); got != "'a'' ) RUNSQL(''x'" {
		t.Fatal(got)
	}
	bad := spoolEntry{name: "QPRINT", job: "123456/U/J') DLTF", number: 1}
	if _, err := spoolTextRequest(bad); err == nil {
		t.Fatal("job name accepted")
	}
}

func TestIBMiFiles(t *testing.T) {
	table, err := parseIBMiCSV("\"NAME\",\"N\"\r\n\"=1+1 <b>&\",-12.50\r\n\"two\r\nlines, \"\"q\"\"\",.5\r\n\"0012\",\r\n\"@x\",1234567890123456\r\n")
	if err != nil || len(table.rows) != 4 || table.rows[1][0].text != "two\r\nlines, \"q\"" || table.rows[2][1].text != "" {
		t.Fatalf("%v %+v", err, table)
	}
	for _, bad := range []string{"", "\"a", "\"a\",\"b\"\n1\n"} {
		if _, err := parseIBMiCSV(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	data, err := tableCSV(table)
	if err != nil || !strings.Contains(string(data), "'=1+1 <b>&,-12.50\r\n") || !strings.Contains(string(data), "'@x,") {
		t.Fatalf("csv: %v %q", err, data)
	}
	if page := string(tableHTML(table)); strings.Contains(page, "<b>") || !strings.Contains(page, "=1+1 &lt;b&gt;&amp;</td>") {
		t.Fatal(page)
	}
	data, err = tableXLSX(table.pick([]bool{true, true}))
	if err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range z.File {
		r, err := file.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, _ := io.ReadAll(r)
		for d := xml.NewDecoder(bytes.NewReader(content)); ; {
			if _, err := d.Token(); errors.Is(err, io.EOF) {
				break
			} else if err != nil {
				t.Fatalf("%s: %v: %s", file.Name, err, content)
			}
		}
		if file.Name == "xl/worksheets/sheet1.xml" {
			sheet := string(content)
			if strings.Contains(sheet, "<f>") || !strings.Contains(sheet, "<c><v>-12.50</v></c>") ||
				!strings.Contains(sheet, `>1234567890123456</t>`) || !strings.Contains(sheet, `>0012</t>`) {
				t.Fatal(sheet)
			}
		}
	}
	if only := table.pick([]bool{false, true}); !slices.Equal(only.names, []string{"N"}) || len(only.rows[0]) != 1 {
		t.Fatalf("%+v", only)
	}
	pdf := spoolPDF(slices.Repeat([]string{"x"}, 67))
	if !bytes.Contains(pdf, []byte("/Count 2 ")) {
		t.Fatalf("%s", pdf)
	}
}

// ibmiHost answers RCMD as an IBM i would, over the fake server's folder.
type ibmiHost struct {
	mu     sync.Mutex
	csv    string
	fail   string // a command that fails
	during func() // runs while a command does
}

var clPath = regexp.MustCompile(`(?:DIR|TOSTMF)\('([^']*)'\)`)

func (h *ibmiHost) rcmd(command string, local func(string) string) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	name, _, _ := strings.Cut(command, " ")
	if name == h.fail {
		return "550 CPF9999 it did not work."
	}
	if h.during != nil && name == "CPYTOIMPF" {
		h.during()
	}
	m := clPath.FindStringSubmatch(command)
	switch name {
	case "MKDIR":
		if err := os.MkdirAll(local(m[1]), 0o700); err != nil {
			return "550 no"
		}
	case "CPYTOIMPF":
		if err := os.WriteFile(local(m[1]), []byte(h.csv), 0o600); err != nil {
			return "550 no"
		}
	}
	return "250 done"
}

func TestIBMiFetch(t *testing.T) {
	host := &ibmiHost{}
	server := newFakeFTP(t, func(f *fakeFTP) { f.ibmi, f.rcmd = true, host.rcmd })
	f := ftpFiles(t, server, ftpExplicit)
	progress := func(string) {}
	left := func() []string {
		names, _ := filepath.Glob(filepath.Join(server.root, "tmp", "*"))
		return names
	}
	commands := func() (out []string) {
		for _, line := range server.log() {
			if command, ok := strings.CutPrefix(line, "RCMD "); ok {
				out = append(out, command)
			}
		}
		return out
	}

	host.csv = "\"ORDINAL_POSITION\",\"SPOOLED_DATA\"\r\n2,\"second\"\r\n1,\"  first\"\r\n"
	request, err := spoolTextRequest(spoolEntry{name: "QPRINT", job: "123456/QUSER/QPADEV0001", number: 2})
	if err != nil {
		t.Fatal(err)
	}
	table, err := f.ibmiFetch(t.Context(), request, progress)
	if err != nil {
		t.Fatal(err)
	}
	if lines, err := spoolLines(table); err != nil || !slices.Equal(lines, []string{"  first", "second"}) {
		t.Fatal(lines, err)
	}
	sent := commands()
	if len(sent) != 4 || !strings.HasPrefix(sent[0], "MKDIR DIR('/tmp/kaliumterm-") || !strings.Contains(sent[0], "DTAAUT(*EXCLUDE)") ||
		!strings.Contains(sent[1], "JOB_NAME => ''123456/QUSER/QPADEV0001''") || !strings.HasPrefix(sent[2], "CPYTOIMPF FROMFILE(QTEMP/KTSPD *FIRST)") ||
		sent[3] != "DLTF FILE(QTEMP/KTSPD)" || len(left()) != 0 {
		t.Fatalf("%q, left %v", sent, left())
	}

	host.csv = "\"SPOOLED_FILE_NAME\",\"JOB\",\"N\",\"S\",\"Q\",\"P\",\"C\"\r\n\"QPRINT\",\"123456/U/J\",1,\"READY\",\"Q\",3,\"x\"\r\n\"A') X\",\"123456/U/J\",1,\"\",\"\",1,\"\"\r\n"
	if table, err = f.ibmiFetch(t.Context(), spoolListRequest(), progress); err != nil {
		t.Fatal(err)
	}
	if entries, skipped, err := spoolEntries(table); err != nil || len(entries) != 1 || skipped != 1 {
		t.Fatal(entries, skipped, err)
	}

	// The statement stays inside its CL string.
	host.csv = "\"A\"\r\n1\r\n"
	request, err = queryRequest("select 'x'') COMMIT(*CHG' from t")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.ibmiFetch(t.Context(), request, progress); err != nil {
		t.Fatal(err)
	}
	if !slices.ContainsFunc(commands(), func(c string) bool {
		return c == "RUNSQL SQL('CREATE TABLE QTEMP.KTSQL AS (select ''x'''') COMMIT(*CHG'' from t) WITH DATA') COMMIT(*NONE)"
	}) {
		t.Fatalf("%q", commands())
	}

	member, _ := memberRequest("QIWS/QCUSTCDT")
	for _, fail := range []string{"MKDIR", "RUNSQL", "CPYTOIMPF"} {
		host.fail = fail
		r := member
		if fail == "RUNSQL" {
			r = request
		}
		if _, err := f.ibmiFetch(t.Context(), r, progress); err == nil || !strings.Contains(err.Error(), "550 CPF9999 it did not work.") || len(left()) != 0 {
			t.Fatalf("%s: %v, left %v", fail, err, left())
		}
	}
	host.fail = ""

	// Canceled while the host works: cleaned up over another connection.
	ctx, cancel := context.WithCancel(t.Context())
	host.during = cancel
	if _, err := f.ibmiFetch(ctx, member, progress); !errors.Is(err, context.Canceled) || len(left()) != 0 {
		t.Fatalf("cancel: %v, left %v", err, left())
	}
}

func TestIBMiDataWindow(t *testing.T) {
	host := &ibmiHost{csv: "\"CUSNUM\",\"LSTNAM\"\r\n938472,\"Henning\"\r\n"}
	server := newFakeFTP(t, func(f *fakeFTP) { f.ibmi, f.rcmd = true, host.rcmd })
	w := ftpFiles(t, server, ftpExplicit).w
	w.ctx = t.Context()
	a := newNativeApp(w, nil)
	d := a.openIBMiData(fileTarget{Host: "i", FTP: ftpExplicit}, "host")
	t.Cleanup(d.closed)
	// No saved password here: the window asks for it.
	d.v.session.ask = func(context.Context, string, bool) (string, bool) { return "secret", true }
	tt := ui.NewTester(d.view, 1000, 700)
	t.Cleanup(tt.Close)
	wait := func(what string, ok func() bool) {
		t.Helper()
		for range 500 {
			tt.Frame()
			if ok() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no %s: %q %v %q", what, d.status.Peek(), d.result.Peek(), tt.Texts())
	}
	click := func(label string) {
		t.Helper()
		if err := tt.Click(label); err != nil {
			t.Fatal(label, err)
		}
		tt.Frame()
	}
	tt.Frame()
	d.source.Set("qiws/qcustcdt")
	click("Load file")
	wait("records", func() bool { _, ok := tt.Find("Save as CSV…"); return ok })
	tt.Frame()
	path := filepath.Join(t.TempDir(), "export.csv")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	pick := pickScreenSave
	t.Cleanup(func() { pickScreenSave = pick })
	pickScreenSave = func(*mygo.Window, string, string) (string, error) { return path, nil }
	click("CUSNUM") // leaves that field out
	click("Save as CSV…")
	wait("question", func() bool { _, ok := tt.Find("Replace the file?"); return ok })
	if got, _ := os.ReadFile(path); string(got) != "keep" {
		t.Fatalf("overwritten without asking: %q", got)
	}
	click("Replace")
	wait("file", func() bool { got, _ := os.ReadFile(path); return string(got) == "\ufeffLSTNAM\r\nHenning\r\n" })
}

func TestIBMiNeedsIBMi(t *testing.T) {
	server := newFakeFTP(t, nil)
	member, _ := memberRequest("A/B")
	if _, err := ftpFiles(t, server, ftpExplicit).ibmiFetch(t.Context(), member, func(string) {}); err == nil ||
		slices.ContainsFunc(server.log(), func(c string) bool { return strings.HasPrefix(c, "RCMD") }) {
		t.Fatal(err, server.log())
	}
}

// TestIBMiLive reads from a real host, such as pub400.com with FTPS explicit on
// port 21. It runs only with PUB400_USER and PUB400_PASS set, and leaves
// nothing behind.
func TestIBMiLive(t *testing.T) {
	user, password := os.Getenv("PUB400_USER"), os.Getenv("PUB400_PASS")
	if user == "" || password == "" {
		t.Skip("set PUB400_USER and PUB400_PASS")
	}
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	f := (&workspace{ctx: t.Context(), store: store}).newFileSession(t.Context(),
		fileTarget{Destination: user + "@pub400.com", FTP: ftpExplicit})
	defer f.Close()
	// One try only: repeated wrong passwords disable the profile.
	f.ask = func(_ context.Context, _ string, again bool) (string, bool) { return password, !again }
	fetch := func(name string, r ibmiRequest, err error) *ibmiTable {
		t.Helper()
		if err != nil {
			t.Fatal(name, err)
		}
		table, err := f.ibmiFetch(t.Context(), r, func(step string) { t.Log(name, step) })
		if err != nil {
			t.Fatal(name, err)
		}
		t.Logf("%s: %v, %d records", name, table.names, len(table.rows))
		return table
	}
	member, err := memberRequest("QIWS/QCUSTCDT")
	table := fetch("member", member, err)
	if len(table.rows) == 0 {
		t.Fatal("no records")
	}
	t.Logf("first record: %+v", table.rows[0])
	query, err := queryRequest("SELECT CUSNUM, LSTNAM, BALDUE FROM QIWS.QCUSTCDT ORDER BY CUSNUM")
	fetch("query", query, err)
	with, err := queryRequest("WITH A AS (SELECT CUSNUM FROM QIWS.QCUSTCDT) SELECT * FROM A")
	fetch("with", with, err)
	entries, skipped, err := spoolEntries(fetch("spool list", spoolListRequest(), nil))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d spooled files, %d skipped", len(entries), skipped)
	if len(entries) > 0 {
		r, err := spoolTextRequest(entries[0])
		lines, err := spoolLines(fetch("spooled file", r, err))
		if err != nil {
			t.Fatal(err)
		}
		t.Log(strings.Join(lines[:min(len(lines), 20)], "\n"))
	}
}

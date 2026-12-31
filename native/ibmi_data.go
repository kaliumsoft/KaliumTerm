package native

// IBM i data over FTP: CL commands go as RCMD, and the host converts a file to
// a UTF-8 CSV stream file with CPYTOIMPF. The host knows its packed, zoned and
// date types and its CCSIDs better than a decoder here would.

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"net/textproto"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"

	"kaliumterm/i18n"
)

const (
	maxIBMiBytes = 64 << 20
	maxIBMiRows  = 200_000
	maxIBMiSQL   = 4000
	maxSpools    = 500
)

var (
	// Quoted names and names with a period are not taken.
	ibmiName  = regexp.MustCompile(`^[A-Z$#@][A-Z0-9_$#@]{0,9}$`)
	spoolName = regexp.MustCompile(`^[A-Z$#@][A-Z0-9_.$#@]{0,9}$`)
	jobName   = regexp.MustCompile(`^[0-9]{6}/[A-Z0-9_.$#@]{1,10}/[A-Z0-9_.$#@]{1,10}$`)
)

// ibmiCell is a CSV field. The host quotes text and leaves numbers bare.
type ibmiCell struct {
	text   string
	quoted bool
}

type ibmiTable struct {
	names []string
	rows  [][]ibmiCell
}

// ibmiRequest is one export: a statement to run into QTEMP first, or none, and
// the file member CPYTOIMPF reads.
type ibmiRequest struct {
	sql, temp    string // temp is the QTEMP file sql creates
	from, member string
}

// memberRequest reads LIBRARY/FILE or LIBRARY/FILE.MEMBER.
func memberRequest(source string) (ibmiRequest, error) {
	library, file, ok := strings.Cut(strings.ToUpper(strings.TrimSpace(source)), "/")
	file, member, hasMember := strings.Cut(file, ".")
	if !hasMember {
		member = "*FIRST"
	}
	if !ok || !ibmiName.MatchString(library) || !ibmiName.MatchString(file) || hasMember && !ibmiName.MatchString(member) {
		return ibmiRequest{}, errors.New(i18n.T("enter LIBRARY/FILE or LIBRARY/FILE.MEMBER; each name has 1 to 10 letters, digits, _ $ # or @"))
	}
	return ibmiRequest{from: library + "/" + file, member: member}, nil
}

func tempRequest(name, statement string) ibmiRequest {
	return ibmiRequest{sql: "CREATE TABLE QTEMP." + name + " AS (" + statement + ") WITH DATA",
		temp: "QTEMP/" + name, from: "QTEMP/" + name, member: "*FIRST"}
}

// queryRequest accepts one SELECT or WITH statement. This stops accidents, not
// the user: a function the statement calls may still change things.
func queryRequest(text string) (ibmiRequest, error) {
	fail := func(reason string) (ibmiRequest, error) { return ibmiRequest{}, errors.New(reason) }
	text = strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(text))
	if len(text) > maxIBMiSQL {
		return fail(i18n.T("the statement is too long"))
	}
	for _, r := range text {
		if r < ' ' || r > '~' {
			return fail(i18n.T("only printable ASCII can be sent; write other characters as UX'....'"))
		}
	}
	if strings.Contains(strings.ToUpper(text), "QCMDEXC") {
		return fail(i18n.T("QCMDEXC runs commands and cannot be used here"))
	}
	var quote byte
	var bare strings.Builder // the statement without its quoted parts
	depth := 0
	for i := 0; i < len(text); i++ {
		switch c := text[i]; {
		case quote != 0:
			if c == quote {
				quote = 0
			}
			continue
		case c == '\'' || c == '"':
			quote = c
			c = ' '
			bare.WriteByte(c)
		case c == '-' && strings.HasPrefix(text[i:], "--"), c == '/' && strings.HasPrefix(text[i:], "/*"):
			return fail(i18n.T("comments cannot be used"))
		case c == ';':
			if i != len(text)-1 {
				return fail(i18n.T("only one statement can be run"))
			}
			text = text[:i]
		case c == '(':
			depth++
			bare.WriteByte(c)
		case c == ')':
			if depth--; depth < 0 {
				return fail(i18n.T("the parentheses do not match"))
			}
			bare.WriteByte(c)
		default:
			bare.WriteByte(c)
		}
	}
	if quote != 0 || depth != 0 {
		return fail(i18n.T("a quote or parenthesis is not closed"))
	}
	words := strings.FieldsFunc(strings.ToUpper(bare.String()), func(r rune) bool {
		return !(r == '_' || r == '$' || r == '#' || r == '@' || unicode.IsLetter(r) || unicode.IsDigit(r))
	})
	if len(words) == 0 || words[0] != "SELECT" && words[0] != "WITH" {
		return fail(i18n.T("enter a SELECT or WITH statement"))
	}
	// FROM FINAL TABLE (INSERT …) and its relatives change data.
	for _, word := range words {
		if word == "INSERT" || word == "UPDATE" || word == "DELETE" || word == "MERGE" {
			return fail(i18n.T("%s cannot be used: only reading is allowed", word))
		}
	}
	return tempRequest("KTSQL", text), nil
}

// clString is a CL character value: nothing in s can end it.
func clString(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// limitedData collects a download, and ends it when canceled or too large.
type limitedData struct {
	ctx      context.Context
	data     []byte
	progress func(string)
}

func (w *limitedData) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	if len(w.data)+len(p) > maxIBMiBytes {
		return 0, fmt.Errorf(i18n.T("the result is larger than %s; select fewer records"), fileSize(maxIBMiBytes))
	}
	w.data = append(w.data, p...)
	w.progress(i18n.T("Downloading… %s", fileSize(uint64(len(w.data)))))
	return len(p), nil
}

// ibmiFetch runs r and reads the result. It removes what it made on the host,
// and returns the table together with an error if that fails. ctx cancels by
// closing the connection; the session stays, to clean up over another one.
func (f *fileSession) ibmiFetch(ctx context.Context, r ibmiRequest, progress func(string)) (table *ibmiTable, err error) {
	progress(i18n.T("Connecting…"))
	c, err := f.ftpConnect()
	if err != nil {
		return nil, err
	}
	if !c.ibmi {
		f.ftpDone(c)
		return nil, errors.New(i18n.T("this server is not IBM i"))
	}
	conn := c.conn
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	var left error // what could not be removed from the host
	defer func() {
		if !stop() {
			c.broke, err = true, context.Canceled
		}
		f.ftpDone(c)
		err = errors.Join(err, left)
	}()
	// shortcut: a command silent for over sftpIdleTimeout ends the connection;
	// give commands their own deadline if large queries need longer.
	command := func(what, format string, args ...any) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		progress(i18n.T(what) + "…")
		_, _, err := c.cmd(2, "RCMD "+format, args...)
		var reply *textproto.Error
		if errors.As(err, &reply) {
			return fmt.Errorf(i18n.T("%s failed: %d %s"), i18n.T(what), reply.Code, plainText(reply.Msg))
		}
		return err
	}

	// A folder of our own that nobody else may read; /tmp is shared.
	random := make([]byte, 8)
	_, _ = rand.Read(random)
	dir := fmt.Sprintf("/tmp/kaliumterm-%x", random)
	stream := dir + "/data.csv"
	if err := command(i18n.K("Creating a temporary folder"), "MKDIR DIR(%s) DTAAUT(*EXCLUDE) OBJAUT(*NONE)", clString(dir)); err != nil {
		return nil, err
	}
	created := false
	defer func() {
		if ctx.Err() != nil {
			c.broke = true
		}
		// A connection that ends takes its QTEMP with it.
		if created && !c.broke {
			if _, _, failed := c.cmd(2, "RCMD DLTF FILE(%s)", r.temp); failed != nil {
				c.broke = true
			}
		}
		other := c
		if c.broke {
			again, failed := f.ftpConnect()
			if failed != nil {
				left = fmt.Errorf(i18n.T("%s may remain on the server: %w"), dir, failed)
				return
			}
			defer f.ftpDone(again)
			other = again
		}
		_ = other.Remove(stream, false) // it may not have been made
		if failed := other.Remove(dir, true); failed != nil {
			left = fmt.Errorf(i18n.T("%s may remain on the server: %w"), dir, failed)
		}
	}()

	if r.sql != "" {
		if err := command(i18n.K("Running the query"), "RUNSQL SQL(%s) COMMIT(*NONE)", clString(r.sql)); err != nil {
			return nil, err
		}
		created = true
	}
	if err := command(i18n.K("Converting the data"), "CPYTOIMPF FROMFILE(%s %s) TOSTMF(%s) MBROPT(*REPLACE) STMFCCSID(1208) RCDDLM(*CRLF) "+
		`DTAFMT(*DLM) STRDLM('"') FLDDLM(',') DECPNT(*PERIOD) DATFMT(*ISO) TIMFMT(*ISO) RMVBLANK(*TRAILING) ADDCOLNAM(*SQL)`,
		r.from, r.member, clString(stream)); err != nil {
		return nil, err
	}
	out := &limitedData{ctx: ctx, progress: progress}
	if err := c.Download(stream, out); err != nil {
		return nil, fmt.Errorf("download: %w", err)
	}
	return parseIBMiCSV(string(out.data))
}

// parseIBMiCSV reads CPYTOIMPF output, keeping which fields were quoted, which
// encoding/csv does not tell.
func parseIBMiCSV(data string) (*ibmiTable, error) {
	data = strings.TrimPrefix(data, "\ufeff")
	var records [][]ibmiCell
	var record []ibmiCell
	for len(data) > 0 {
		var cell ibmiCell
		if data[0] == '"' {
			cell.quoted = true
			var text strings.Builder
			for data = data[1:]; ; {
				i := strings.IndexByte(data, '"')
				if i < 0 {
					return nil, errors.New(i18n.T("the server's data ends inside a quoted field"))
				}
				text.WriteString(data[:i])
				data = data[i+1:]
				if !strings.HasPrefix(data, `"`) {
					break
				}
				text.WriteByte('"')
				data = data[1:]
			}
			cell.text = text.String()
		}
		end := strings.IndexAny(data, ",\n")
		if end < 0 {
			end = len(data)
		}
		cell.text += strings.TrimSuffix(data[:end], "\r")
		record = append(record, cell)
		last := end == len(data) || data[end] == '\n'
		comma := end < len(data) && data[end] == ','
		data = data[min(end+1, len(data)):]
		if comma && data == "" {
			record, last = append(record, ibmiCell{}), true
		}
		if last {
			if len(records) > maxIBMiRows {
				return nil, fmt.Errorf(i18n.T("the result has more than %d records"), maxIBMiRows)
			}
			records, record = append(records, record), nil
		}
	}
	if len(records) == 0 {
		return nil, errors.New(i18n.T("the server returned no field names"))
	}
	t := &ibmiTable{rows: records[1:]}
	for _, cell := range records[0] {
		t.names = append(t.names, cell.text)
	}
	for i, row := range t.rows {
		if len(row) != len(t.names) {
			return nil, fmt.Errorf(i18n.T("record %d has %d fields, not %d"), i+1, len(row), len(t.names))
		}
	}
	return t, nil
}

// pick is the table with the fields keep marks.
func (t *ibmiTable) pick(keep []bool) *ibmiTable {
	out := &ibmiTable{rows: make([][]ibmiCell, len(t.rows))}
	for col, name := range t.names {
		if !keep[col] {
			continue
		}
		out.names = append(out.names, name)
		for i, row := range t.rows {
			out.rows[i] = append(out.rows[i], row[col])
		}
	}
	return out
}

// spoolEntry is a spooled file of the user.
type spoolEntry struct {
	name, job      string
	number         int
	status, queue  string
	pages, created string
}

// spoolListRequest lists the user's newest spooled files. It only reads.
func spoolListRequest() ibmiRequest {
	return tempRequest("KTSPL", "SELECT SPOOLED_FILE_NAME, JOB_NAME, FILE_NUMBER, STATUS, OUTPUT_QUEUE_NAME, TOTAL_PAGES, CREATE_TIMESTAMP "+
		"FROM QSYS2.OUTPUT_QUEUE_ENTRIES_BASIC WHERE USER_NAME = USER ORDER BY CREATE_TIMESTAMP DESC FETCH FIRST "+strconv.Itoa(maxSpools)+" ROWS ONLY")
}

// spoolEntries reads the list, leaving out entries whose names cannot be sent
// back safely, and counts those.
func spoolEntries(t *ibmiTable) (entries []spoolEntry, skipped int, err error) {
	if len(t.names) != 7 {
		return nil, 0, errors.New(i18n.T("unexpected list of spooled files"))
	}
	for _, row := range t.rows {
		number, err := strconv.Atoi(row[2].text)
		e := spoolEntry{name: row[0].text, job: row[1].text, number: number, status: row[3].text, queue: row[4].text,
			pages: row[5].text, created: row[6].text}
		if err != nil || !e.valid() {
			skipped++
			continue
		}
		entries = append(entries, e)
	}
	return entries, skipped, nil
}

func (e spoolEntry) valid() bool {
	return spoolName.MatchString(e.name) && jobName.MatchString(e.job) && e.number > 0 && e.number <= 999_999
}

func spoolTextRequest(e spoolEntry) (ibmiRequest, error) {
	if !e.valid() {
		return ibmiRequest{}, errors.New(i18n.T("this spooled file's name cannot be used"))
	}
	return tempRequest("KTSPD", fmt.Sprintf("SELECT ORDINAL_POSITION, SPOOLED_DATA FROM TABLE(SYSTOOLS.SPOOLED_FILE_DATA("+
		"JOB_NAME => %s, SPOOLED_FILE_NAME => %s, SPOOLED_FILE_NUMBER => %d)) AS X", clString(e.job), clString(e.name), e.number)), nil
}

// spoolLines puts the text in order, with nothing but printable characters.
func spoolLines(t *ibmiTable) ([]string, error) {
	if len(t.names) != 2 {
		return nil, errors.New(i18n.T("unexpected spooled file data"))
	}
	order := func(row []ibmiCell) int { n, _ := strconv.Atoi(row[0].text); return n }
	slices.SortStableFunc(t.rows, func(a, b []ibmiCell) int { return order(a) - order(b) })
	lines := make([]string, len(t.rows))
	for i, row := range t.rows {
		lines[i] = strings.Map(func(r rune) rune {
			if unicode.IsPrint(r) {
				return r
			}
			return ' '
		}, row[1].text)
	}
	return lines, nil
}

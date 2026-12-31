package native

// A passive-mode FTP and FTPS client. github.com/jlaffaye/ftp has no way to
// send SYST or SITE, which IBM i needs, so this is our own.

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/textproto"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"kaliumterm/i18n"
)

// The ways to FTP, as shown and saved.
var (
	ftpExplicit = i18n.K("FTPS explicit") // AUTH TLS
	ftpImplicit = i18n.K("FTPS implicit")
	ftpPlain    = i18n.K("Plain FTP")
)

func isFTP(mode string) bool { return mode == ftpExplicit || mode == ftpImplicit || mode == ftpPlain }

const (
	maxFTPListing = 32 << 20
	maxFTPEntries = 200_000
)

var errFTPLogin = i18n.Error("the server refused the login")

// ftpConn ends a connection that stays silent, and one of a canceled session.
type ftpConn struct {
	net.Conn
	stop func() bool
}

func (c ftpConn) Read(p []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(sftpIdleTimeout))
	return c.Conn.Read(p)
}

func (c ftpConn) Write(p []byte) (int, error) {
	_ = c.SetDeadline(time.Now().Add(sftpIdleTimeout))
	return c.Conn.Write(p)
}

func (c ftpConn) Close() error {
	c.stop()
	return c.Conn.Close()
}

func dialFTPConn(ctx context.Context, address string) (ftpConn, error) {
	conn, err := (&net.Dialer{Timeout: mainframeTimeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return ftpConn{}, err
	}
	return ftpConn{conn, context.AfterFunc(ctx, func() { _ = conn.Close() })}, nil
}

// ftpClient is one control connection, used by one operation at a time.
type ftpClient struct {
	ctx  context.Context
	conn net.Conn
	text *textproto.Conn
	tls  *tls.Config // nil only for plain FTP
	ip   string      // the server's; data connections go nowhere else

	mlst, ibmi bool
	home       string
	broke      bool // the connection cannot be used again
	used       time.Time
	// discard removes an incomplete upload over another connection.
	discard func(name string) error
}

// dialFTP connects, securing the control connection unless config is nil. It
// never falls back to plain text.
func dialFTP(ctx context.Context, address string, config *tls.Config, implicit bool) (*ftpClient, error) {
	raw, err := dialFTPConn(ctx, address)
	if err != nil {
		return nil, err
	}
	ip, _, _ := net.SplitHostPort(raw.RemoteAddr().String())
	c := &ftpClient{ctx: ctx, conn: raw, tls: config, ip: ip, used: time.Now()}
	if config != nil && implicit {
		c.conn = tls.Client(raw, config)
	}
	c.text = textproto.NewConn(c.conn)
	fail := func(err error) (*ftpClient, error) {
		c.Close()
		return nil, fmt.Errorf("FTP %s: %w", address, err)
	}
	if _, _, err := c.text.ReadResponse(220); err != nil {
		return fail(err)
	}
	if config != nil && !implicit {
		if _, _, err := c.cmd(234, "AUTH TLS"); err != nil {
			return fail(fmt.Errorf(i18n.T("the server does not offer TLS: %w"), err))
		}
		// Anything already read would be taken as protected.
		if c.text.R.Buffered() > 0 {
			return fail(errors.New(i18n.T("unexpected data before TLS")))
		}
		secured := tls.Client(raw, config)
		if err := secured.HandshakeContext(ctx); err != nil {
			return fail(err)
		}
		c.conn, c.text = secured, textproto.NewConn(secured)
	}
	return c, nil
}

func (c *ftpClient) Close() {
	c.broke = true
	_ = c.conn.Close()
}

// fail notes a connection that is out of step with the server.
func (c *ftpClient) fail(err error) error {
	var reply *textproto.Error
	if err != nil && (!errors.As(err, &reply) || reply.Code == 421) {
		c.broke = true
	}
	return err
}

// cmd sends a command and reads its reply, of code want; 0 takes any.
func (c *ftpClient) cmd(want int, format string, args ...any) (int, string, error) {
	line := fmt.Sprintf(format, args...)
	if strings.ContainsAny(line, "\r\n\x00") {
		return 0, "", errors.New(i18n.T("a name or password with a line break cannot be used over FTP"))
	}
	if err := c.text.PrintfLine("%s", line); err != nil {
		return 0, "", c.fail(err)
	}
	code, message, err := c.text.ReadResponse(want)
	return code, message, c.fail(err)
}

// login signs in, protects the data connections and sets up the session.
func (c *ftpClient) login(user, password string) error {
	code, message, err := c.cmd(0, "USER %s", user)
	if err == nil && code == 331 {
		code, message, err = c.cmd(0, "PASS %s", password)
	}
	switch {
	case err != nil:
		return err
	case code == 530:
		return fmt.Errorf("%w: %s", errFTPLogin, plainText(message))
	case code != 230 && code != 232:
		return fmt.Errorf(i18n.T("FTP login: %d %s"), code, plainText(message))
	}
	if c.tls != nil {
		if _, _, err := c.cmd(2, "PBSZ 0"); err != nil {
			return err
		}
		if _, _, err := c.cmd(2, "PROT P"); err != nil {
			return fmt.Errorf(i18n.T("the server does not encrypt data connections: %w"), err)
		}
	}
	if _, _, err := c.cmd(2, "TYPE I"); err != nil {
		return err
	}
	code, message, err = c.cmd(0, "SYST")
	if err != nil {
		return err
	}
	c.ibmi = code == 215 && strings.Contains(message, "OS/400")
	if c.ibmi {
		// Name format 1 is IFS paths, which also reach /QSYS.LIB members;
		// list format 1 is the Unix one.
		if _, _, err := c.cmd(2, "SITE NAMEFMT 1"); err != nil {
			return fmt.Errorf(i18n.T("IBM i refused IFS path names: %w"), err)
		}
		if _, _, err := c.cmd(2, "SITE LISTFMT 1"); err != nil && c.broke {
			return err
		}
	}
	code, message, err = c.cmd(0, "FEAT")
	if err != nil {
		return err
	}
	if code == 211 {
		for _, line := range strings.Split(message, "\n") {
			switch name, _, _ := strings.Cut(strings.ToUpper(strings.TrimSpace(line)), " "); name {
			case "MLST":
				c.mlst = true
			case "UTF8":
				_, _, _ = c.cmd(0, "OPTS UTF8 ON")
			}
		}
	}
	c.home, err = c.pwd()
	return err
}

func (c *ftpClient) pwd() (string, error) {
	_, message, err := c.cmd(257, "PWD")
	if err != nil {
		return "", err
	}
	if rest, ok := strings.CutPrefix(message, `"`); ok {
		for i := 0; i < len(rest); i++ {
			if rest[i] != '"' {
				continue
			}
			if i+1 < len(rest) && rest[i+1] == '"' { // a doubled quote
				i++
				continue
			}
			if dir := strings.ReplaceAll(rest[:i], `""`, `"`); path.IsAbs(dir) {
				return dir, nil
			}
			break
		}
	}
	return "", errors.New(i18n.T("the server did not report an absolute folder path"))
}

var (
	epsvReply = regexp.MustCompile(`\|\|\|(\d{1,5})\|`)
	pasvReply = regexp.MustCompile(`\d+,\d+,\d+,\d+,(\d+),(\d+)`)
)

// passive opens a data connection. The address a server names is ignored, so
// it cannot send the client elsewhere.
func (c *ftpClient) passive() (ftpConn, error) {
	code, message, err := c.cmd(0, "EPSV")
	if err != nil {
		return ftpConn{}, err
	}
	port := 0
	if m := epsvReply.FindStringSubmatch(message); code == 229 && m != nil {
		port, _ = strconv.Atoi(m[1])
	} else {
		_, message, err := c.cmd(227, "PASV")
		if err != nil {
			return ftpConn{}, err
		}
		if m := pasvReply.FindStringSubmatch(message); m != nil {
			high, _ := strconv.Atoi(m[1])
			low, _ := strconv.Atoi(m[2])
			port = high<<8 | low
		}
	}
	if port < 1 || port > 65535 {
		return ftpConn{}, errors.New(i18n.T("invalid passive mode reply"))
	}
	return dialFTPConn(c.ctx, net.JoinHostPort(c.ip, strconv.Itoa(port)))
}

// transfer runs a command that moves data, which fn reads or writes.
func (c *ftpClient) transfer(upload bool, fn func(net.Conn) error, format string, args ...any) error {
	raw, err := c.passive()
	if err != nil {
		return c.fail(err)
	}
	defer raw.Close()
	if _, _, err := c.cmd(1, format, args...); err != nil {
		return err
	}
	var data net.Conn = raw
	if c.tls != nil {
		// The same configuration, so the control connection's session resumes.
		secured := tls.Client(raw, c.tls)
		if err := secured.HandshakeContext(c.ctx); err != nil {
			c.broke = true
			return fmt.Errorf(i18n.T("TLS on the data connection: %w"), err)
		}
		data = secured
	}
	if err := fn(data); err != nil {
		c.broke = true // the server's reply to a cut transfer varies
		return err
	}
	if err := data.Close(); err != nil && upload {
		c.broke = true
		return err
	}
	_, _, err = c.text.ReadResponse(2)
	return c.fail(err)
}

// RealPath resolves a folder; "." is the one the login started in.
func (c *ftpClient) RealPath(name string) (string, error) {
	if !path.IsAbs(name) {
		name = path.Join(c.home, name)
	}
	if _, _, err := c.cmd(2, "CWD %s", name); err != nil {
		return "", err
	}
	return c.pwd()
}

func (c *ftpClient) List(dir string) ([]sftpEntry, error) {
	// Listing the current folder keeps names from being read as options or
	// patterns.
	if _, _, err := c.cmd(2, "CWD %s", dir); err != nil {
		return nil, err
	}
	command, parse := "LIST", parseFTPList
	if c.mlst {
		command, parse = "MLSD", parseFTPFacts
	}
	var raw []byte
	err := c.transfer(false, func(data net.Conn) (err error) {
		if raw, err = io.ReadAll(io.LimitReader(data, maxFTPListing+1)); err == nil && len(raw) > maxFTPListing {
			err = errors.New(i18n.T("the folder listing is too large"))
		}
		return err
	}, "%s", command)
	if err != nil {
		return nil, err
	}
	var entries []sftpEntry
	for _, line := range strings.Split(string(raw), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" || strings.HasPrefix(line, "total ") {
			continue
		}
		e, ok := parse(line, time.Now())
		if !ok {
			// A file left out here would later be overwritten without asking.
			return nil, fmt.Errorf(i18n.T("the server's folder listing is not understood: %s"), plainText(line))
		}
		// A name with a path in it could reach outside the folder.
		if validateFilename(e.Name) != nil {
			continue
		}
		if len(entries) >= maxFTPEntries {
			return nil, errors.New(i18n.T("the folder has too many entries"))
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Lstat asks for one entry, or finds it in its folder's listing.
// shortcut: without MLST each call lists the folder; cache listings if large
// folder transfers prove slow.
func (c *ftpClient) Lstat(name string) (sftpEntry, error) {
	name = path.Clean(name)
	if name == "/" {
		return sftpEntry{Name: "/", IsDir: true, Mode: modeDir}, nil
	}
	if c.mlst {
		_, message, err := c.cmd(250, "MLST %s", name)
		if err == nil {
			for _, line := range strings.Split(message, "\n") {
				if facts, ok := strings.CutPrefix(line, " "); ok {
					if e, ok := parseFTPFacts(facts, time.Time{}); ok {
						e.Name = path.Base(name)
						return e, nil
					}
				}
			}
		} else if c.broke {
			return sftpEntry{}, err
		}
	}
	entries, err := c.List(path.Dir(name))
	if err != nil {
		return sftpEntry{}, err
	}
	base := path.Base(name)
	for _, e := range entries {
		if e.Name == base {
			return e, nil
		}
	}
	// IBM i ignores the case of names, except under /QOpenSys.
	if c.ibmi && !strings.HasPrefix(strings.ToUpper(name), "/QOPENSYS/") {
		for _, e := range entries {
			if strings.EqualFold(e.Name, base) {
				return e, nil
			}
		}
	}
	// Some servers leave hidden files out of listings.
	code, message, err := c.cmd(0, "SIZE %s", name)
	if err != nil {
		return sftpEntry{}, err
	}
	if size, err := strconv.ParseUint(strings.TrimSpace(message), 10, 64); code == 213 && err == nil {
		return sftpEntry{Name: base, Mode: modeFile, Size: size, sizeKnown: true}, nil
	}
	return sftpEntry{}, &fs.PathError{Op: "lstat", Path: name, Err: fs.ErrNotExist}
}

// Stat is Lstat: FTP cannot say where a link leads.
func (c *ftpClient) Stat(name string) (sftpEntry, error) {
	e, err := c.Lstat(name)
	// A link's size is not its file's, and a member's listed size need not be
	// what is transferred.
	if e.isLink() || c.qsys(name) {
		e.sizeKnown = false
	}
	return e, err
}

// qsys reports a path in IBM i's library file system.
func (c *ftpClient) qsys(name string) bool {
	return c.ibmi && strings.HasPrefix(strings.ToUpper(name), "/QSYS.LIB/")
}

func (c *ftpClient) Mkdir(name string) error {
	_, _, err := c.cmd(2, "MKD %s", name)
	return err
}

func (c *ftpClient) Remove(name string, directory bool) error {
	command := "DELE"
	if directory {
		command = "RMD"
	}
	_, _, err := c.cmd(2, "%s %s", command, name)
	return err
}

func (c *ftpClient) Rename(name, next string) error {
	if _, _, err := c.cmd(350, "RNFR %s", name); err != nil {
		return err
	}
	_, _, err := c.cmd(2, "RNTO %s", next)
	return err
}

func (c *ftpClient) SetMode(name string, mode uint32) error {
	_, _, err := c.cmd(2, "SITE CHMOD %o %s", mode&0o7777, name)
	return err
}

func (c *ftpClient) Download(name string, dst io.Writer) error {
	return c.transfer(false, func(data net.Conn) error {
		_, err := io.Copy(dst, data)
		return err
	}, "RETR %s", name)
}

func (c *ftpClient) store(name string, src io.Reader) error {
	return c.transfer(true, func(data net.Conn) error {
		_, err := io.Copy(data, src)
		return err
	}, "STOR %s", name)
}

// Upload writes beside the target and renames, as SFTP does, so that a failed
// upload leaves the old file. A replaced file keeps its permissions.
func (c *ftpClient) Upload(name string, src io.Reader, _ uint32) error {
	// A member cannot have the temporary name: it is written in place.
	if c.qsys(name) {
		return c.store(name, src)
	}
	old, err := c.Lstat(name)
	replacing := err == nil && !old.IsDir
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	// shortcut: a fixed temp name, so two simultaneous uploads of one file collide.
	tmp := name + ".kaliumterm.part"
	if err := c.store(tmp, src); err != nil {
		var removed error
		if c.broke && c.discard != nil {
			removed = c.discard(tmp)
		} else {
			removed = c.Remove(tmp, false)
		}
		var reply *textproto.Error
		if removed != nil && !(errors.As(removed, &reply) && reply.Code == 550) {
			err = fmt.Errorf(i18n.T("%w (an incomplete %s may remain)"), err, tmp)
		}
		return err
	}
	if mode := old.Mode & 0o777; replacing && mode != 0 {
		_ = c.SetMode(tmp, mode) // many servers cannot
	}
	err = c.Rename(tmp, name)
	if err == nil {
		return nil
	}
	if !replacing {
		_ = c.Remove(tmp, false)
		return err
	}
	// The server refuses to rename over a file: set the old one aside.
	backup := tmp + ".old"
	_ = c.Remove(backup, false)
	if c.Rename(name, backup) != nil {
		_ = c.Remove(tmp, false)
		return err
	}
	if err := c.Rename(tmp, name); err != nil {
		if back := c.Rename(backup, name); back != nil {
			return fmt.Errorf(i18n.T("%w (the old file is now %s)"), err, backup)
		}
		_ = c.Remove(tmp, false)
		return err
	}
	_ = c.Remove(backup, false)
	return nil
}

// parseFTPFacts reads a line of MLSD or MLST (RFC 3659).
func parseFTPFacts(line string, _ time.Time) (sftpEntry, bool) {
	facts, name, ok := strings.Cut(line, " ")
	if !ok || !strings.Contains(facts, "=") {
		return sftpEntry{}, false
	}
	e := sftpEntry{Name: name, Mode: 0o010000} // unknown: not copied
	var permissions uint64
	for _, fact := range strings.Split(facts, ";") {
		key, value, _ := strings.Cut(fact, "=")
		switch value := strings.ToLower(value); strings.ToLower(key) {
		case "type":
			switch {
			case value == "file":
				e.Mode = modeFile
			case value == "dir":
				e.IsDir, e.Mode = true, modeDir
			case value == "cdir", value == "pdir":
				e.Name = "." // skipped
			case strings.Contains(value, "link"):
				e.Mode = modeLink
			}
		case "size":
			n, err := strconv.ParseUint(value, 10, 64)
			e.Size, e.sizeKnown = n, err == nil
		case "modify":
			value, _, _ = strings.Cut(value, ".")
			if t, err := time.Parse("20060102150405", value); err == nil {
				e.Modified = uint32(t.Unix())
			}
		case "unix.mode":
			permissions, _ = strconv.ParseUint(value, 8, 32)
		}
	}
	e.Mode |= uint32(permissions) & 0o777
	return e, true
}

// ftpListLine is a line of a Unix-style LIST: type, permissions, links, owner,
// an optional group, size, date and name.
var ftpListLine = regexp.MustCompile(`^([-dlbcps])([-rwxsStTlL]{9})[.+@]?\s+\d+\s+(\S+)\s+(?:\S+\s+)?(\d+)\s+([A-Z][a-z]{2})\s+(\d{1,2})\s+(\d{1,2}:\d{2}|\d{4}) (.+)$`)

func parseFTPList(line string, now time.Time) (sftpEntry, bool) {
	m := ftpListLine.FindStringSubmatch(line)
	if m == nil {
		return sftpEntry{}, false
	}
	e := sftpEntry{Name: m[8], Owner: m[3]}
	size, err := strconv.ParseUint(m[4], 10, 64)
	e.Size, e.sizeKnown = size, err == nil
	switch m[1] {
	case "-":
		e.Mode = modeFile
	case "d":
		e.IsDir, e.Mode = true, modeDir
	case "l":
		e.Mode = modeLink
		e.Name, _, _ = strings.Cut(e.Name, " -> ")
	default:
		e.Mode = 0o010000
	}
	for i, r := range m[2] {
		if r != '-' && r != 'S' && r != 'T' {
			e.Mode |= 1 << (8 - i)
		}
	}
	date := m[5] + " " + m[6] + " "
	if strings.Contains(m[7], ":") { // within the last year
		if t, err := time.Parse("Jan 2 15:04 2006", date+m[7]+" "+strconv.Itoa(now.Year())); err == nil {
			if t.After(now.Add(48 * time.Hour)) {
				t = t.AddDate(-1, 0, 0)
			}
			e.Modified = uint32(t.Unix())
		}
	} else if t, err := time.Parse("Jan 2 2006", date+m[7]); err == nil {
		e.Modified = uint32(t.Unix())
	}
	return e, true
}

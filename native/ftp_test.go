package native

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math/big"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"kaliumterm/storage"

	"github.com/egoist/mygo/ui"
)

// fakeFTP is an FTP server over a folder.
type fakeFTP struct {
	root                   string
	implicit, noTLS, ibmi  bool
	config                 *tls.Config
	pool                   *x509.CertPool
	address                string
	port                   uint16
	mu                     sync.Mutex
	commands               []string
	clearData, freshData   int // data connections without TLS, or with a new session
	extraListing, password string
	// rcmd runs a CL command and returns the reply line.
	rcmd func(command string, local func(string) string) string
}

func (f *fakeFTP) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.commands)
}

func newFakeFTP(t *testing.T, setup func(*fakeFTP)) *fakeFTP {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "ftp"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true,
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	f := &fakeFTP{root: t.TempDir(), password: "secret", pool: x509.NewCertPool(),
		config: &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}}}
	f.pool.AddCert(cert)
	if setup != nil {
		setup(f)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { listener.Close() })
	f.address = listener.Addr().String()
	f.port = uint16(listener.Addr().(*net.TCPAddr).Port)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return f
}

func (f *fakeFTP) serve(conn net.Conn) {
	defer func() { conn.Close() }()
	protected := false
	if f.implicit {
		conn = tls.Server(conn, f.config)
	}
	reader := bufio.NewReader(conn)
	reply := func(format string, args ...any) { fmt.Fprintf(conn, format+"\r\n", args...) }
	var passive net.Listener
	cwd, from := "/", ""
	local := func(name string) string {
		if !path.IsAbs(name) {
			name = path.Join(cwd, name)
		}
		return filepath.Join(f.root, filepath.FromSlash(path.Clean(name)))
	}
	transfer := func(fn func(io.ReadWriter)) {
		reply("150 opening")
		data, err := passive.Accept()
		passive.Close()
		if err != nil {
			return
		}
		if protected {
			secured := tls.Server(data, f.config)
			if err := secured.Handshake(); err != nil {
				data.Close()
				reply("425 TLS failed")
				return
			}
			if !secured.ConnectionState().DidResume {
				f.mu.Lock()
				f.freshData++
				f.mu.Unlock()
			}
			data = secured
		} else {
			f.mu.Lock()
			f.clearData++
			f.mu.Unlock()
		}
		fn(data)
		data.Close()
		reply("226 done")
	}
	result := func(err error, code int) {
		if err != nil {
			reply("550 %v", errors.Unwrap(err))
		} else {
			reply("%d ok", code)
		}
	}
	reply("220 ready")
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		command, arg, _ := strings.Cut(strings.TrimRight(line, "\r\n"), " ")
		f.mu.Lock()
		f.commands = append(f.commands, strings.TrimRight(line, "\r\n"))
		f.mu.Unlock()
		switch command {
		case "AUTH":
			if f.noTLS {
				reply("502 no TLS here")
				continue
			}
			reply("234 go")
			conn = tls.Server(conn, f.config)
			reader = bufio.NewReader(conn)
		case "USER":
			reply("331 password")
		case "PASS":
			if arg != f.password {
				reply("530 wrong")
				continue
			}
			reply("230 in")
		case "PBSZ", "TYPE", "NOOP", "SITE":
			reply("200 ok")
		case "PROT":
			protected = arg == "P"
			reply("200 ok")
		case "SYST":
			if f.ibmi {
				reply("215  OS/400 is the remote operating system.")
			} else {
				reply("215 UNIX Type: L8")
			}
		case "FEAT":
			if f.ibmi {
				reply("502 no")
			} else {
				reply("211-Features\r\n UTF8\r\n211 End")
			}
		case "RCMD":
			if f.rcmd == nil {
				reply("502 unknown")
				continue
			}
			reply("%s", f.rcmd(arg, local))
		case "OPTS":
			reply("200 ok")
		case "PWD":
			reply(`257 "%s" is current`, strings.ReplaceAll(cwd, `"`, `""`))
		case "CWD":
			if info, err := os.Stat(local(arg)); err != nil || !info.IsDir() {
				reply("550 no such folder")
				continue
			}
			if !path.IsAbs(arg) {
				arg = path.Join(cwd, arg)
			}
			cwd = path.Clean(arg)
			reply("250 ok")
		case "EPSV":
			if passive, err = net.Listen("tcp", "127.0.0.1:0"); err != nil {
				return
			}
			reply("229 Entering Extended Passive Mode (|||%d|)", passive.Addr().(*net.TCPAddr).Port)
		case "LIST":
			entries, err := os.ReadDir(local("."))
			if err != nil {
				reply("550 no")
				continue
			}
			transfer(func(data io.ReadWriter) {
				fmt.Fprintf(data, "total %d\r\n%s", len(entries), f.extraListing)
				for _, e := range entries {
					info, err := e.Info()
					if err != nil || strings.HasPrefix(e.Name(), ".") {
						continue // hidden, as vsftpd does
					}
					kind := "-rw-r--r--"
					if info.IsDir() {
						kind = "drwxr-xr-x"
					} else if info.Mode()&fs.ModeSymlink != 0 {
						kind = "lrwxrwxrwx"
					}
					fmt.Fprintf(data, "%s   1 QSECOFR  0  %12d %s %s\r\n", kind, info.Size(), info.ModTime().UTC().Format("Jan _2 15:04"), e.Name())
				}
			})
		case "SIZE":
			if info, err := os.Lstat(local(arg)); err != nil || info.IsDir() {
				reply("550 no")
			} else {
				reply("213 %d", info.Size())
			}
		case "RETR":
			content, err := os.ReadFile(local(arg))
			if err != nil {
				reply("550 no")
				continue
			}
			transfer(func(data io.ReadWriter) { _, _ = data.Write(content) })
		case "STOR":
			file, err := os.Create(local(arg))
			if err != nil {
				reply("550 no")
				continue
			}
			transfer(func(data io.ReadWriter) { _, _ = io.Copy(file, data) })
			file.Close()
		case "DELE", "RMD":
			result(os.Remove(local(arg)), 250)
		case "MKD":
			result(os.Mkdir(local(arg), 0o755), 257)
		case "RNFR":
			from = local(arg)
			reply("350 next")
		case "RNTO":
			if _, err := os.Stat(local(arg)); f.ibmi && err == nil {
				reply("550 exists") // IBM i does not rename over a file
			} else if err := os.Rename(from, local(arg)); err != nil {
				reply("550 no")
			} else {
				reply("250 ok")
			}
		default:
			reply("502 unknown")
		}
	}
}

// ftpFiles is the files session of a saved 5250 host on server.
func ftpFiles(t *testing.T, server *fakeFTP, mode string) *fileSession {
	t.Helper()
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Update(func(data *storage.Data) error {
		data.Hosts = append(data.Hosts, storage.Host{ID: "i", Protocol: storage.Protocol5250, Address: "127.0.0.1",
			Port: 992, Username: "QUSER", FTPPort: server.port, TLSInsecure: true})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	t.Cleanup(cancel)
	f := (&workspace{ctx: ctx, store: store}).newFileSession(ctx, fileTarget{Host: "i", FTP: mode})
	t.Cleanup(f.Close)
	f.ask = func(context.Context, string, bool) (string, bool) { return "secret", true }
	f.warn = func(context.Context) bool { return true }
	return f
}

func TestFTPFiles(t *testing.T) {
	for _, test := range []struct {
		name, mode string
		ibmi       bool
	}{
		{"explicit", ftpExplicit, false}, {"implicit", ftpImplicit, false}, {"plain", ftpPlain, false}, {"IBM i", ftpExplicit, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			server := newFakeFTP(t, func(f *fakeFTP) {
				f.implicit, f.ibmi = test.mode == ftpImplicit, test.ibmi
				// Names that would reach outside the folder are never used.
				f.extraListing = "-rw-r--r--   1 a b 4 Jan  1 2020 ../evil\r\ndrwxr-xr-x   1 a b 4 Jan  1 2020 ..\r\n"
			})
			f := ftpFiles(t, server, test.mode)
			here, there := t.TempDir(), "/"
			if err := os.MkdirAll(filepath.Join(here, "dir"), 0o755); err != nil {
				t.Fatal(err)
			}
			content := strings.Repeat("x\r\n\x00", 50_000)
			for name, data := range map[string]string{"a.bin": content, "dir/empty": "", "dir/.hidden": "h"} {
				if err := os.WriteFile(filepath.Join(here, name), []byte(data), 0o644); err != nil {
					t.Fatal(err)
				}
			}
			current, entries, err := f.list("")
			if err != nil || current != "/" || len(entries) != 0 {
				t.Fatalf("list: %q %+v %v", current, entries, err)
			}
			run := func(kind transferKind, from, to fileSystem, fromDir, toDir string, overwrite bool) {
				t.Helper()
				_, items, err := from.list(fromDir)
				if err != nil {
					t.Fatal(err)
				}
				job := &transferJob{kind: kind, from: from, to: to, fromDir: fromDir, toDir: toDir, items: items,
					conflict: func(context.Context, string) (conflictAnswer, error) {
						return conflictAnswer{overwrite: overwrite, all: true}, nil
					}}
				if err := job.run(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
			run(transferCopy, localFiles{}, f, here, there, false)
			if got, err := os.ReadFile(filepath.Join(server.root, "a.bin")); err != nil || string(got) != content {
				t.Fatalf("upload: %d bytes, %v", len(got), err)
			}
			// Again, over the files there.
			run(transferCopy, localFiles{}, f, here, there, true)
			back := t.TempDir()
			run(transferCopy, f, localFiles{}, there, back, false)
			if got, err := os.ReadFile(filepath.Join(back, "a.bin")); err != nil || string(got) != content {
				t.Fatalf("download: %d bytes, %v", len(got), err)
			}
			if _, err := os.Stat(filepath.Join(back, "dir", "empty")); err != nil {
				t.Fatal(err)
			}
			// A hidden file is not listed, and still found.
			if e, err := f.lstat("/dir/.hidden"); err != nil || e.Size != 1 {
				t.Fatalf("hidden file: %+v %v", e, err)
			}
			if _, err := f.lstat("/nothing"); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("missing file: %v", err)
			}
			// The fake server's files are this computer's, which may ignore case.
			if _, err := f.lstat("/A.BIN"); runtime.GOOS == "linux" && test.ibmi == errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("case of names, IBM i %t: %v", test.ibmi, err)
			}
			if err := os.Remove(filepath.Join(server.root, "dir", ".hidden")); err != nil {
				t.Fatal(err)
			}
			moved := t.TempDir()
			run(transferMove, f, localFiles{}, there, moved, false)
			if left, _ := os.ReadDir(server.root); len(left) != 0 {
				t.Fatalf("left on the server after a move: %v", left)
			}
			if err := f.mkdir("/new"); err != nil {
				t.Fatal(err)
			}
			if err := f.rename("/new", "/renamed"); err != nil {
				t.Fatal(err)
			}
			if err := f.remove("/renamed", true); err != nil {
				t.Fatal(err)
			}
			if err := f.mkdir("/a\r\nDELE b"); err == nil {
				t.Fatal("a name with a line break was sent")
			}
			log := server.log()
			if slices.Contains(log, "SITE NAMEFMT 1") != test.ibmi || slices.Contains(log, "DELE b") || !slices.Contains(log, "TYPE I") {
				t.Fatalf("commands: %q", log)
			}
			server.mu.Lock()
			defer server.mu.Unlock()
			if test.mode == ftpPlain {
				if slices.Contains(log, "AUTH TLS") || server.clearData == 0 {
					t.Fatal("not plain")
				}
			} else if server.clearData != 0 || server.freshData != 0 {
				t.Fatalf("data connections: %d unprotected, %d without the session", server.clearData, server.freshData)
			}
		})
	}
}

func TestFTPSafety(t *testing.T) {
	sent := func(server *fakeFTP, prefix string) bool {
		return slices.ContainsFunc(server.log(), func(c string) bool { return strings.HasPrefix(c, prefix) })
	}
	t.Run("certificate", func(t *testing.T) {
		server := newFakeFTP(t, nil)
		f := ftpFiles(t, server, ftpExplicit)
		f.target = fileTarget{Destination: "QUSER@127.0.0.1", Port: server.port, FTP: ftpExplicit}
		var unknown x509.UnknownAuthorityError
		if _, _, err := f.list(""); !errors.As(err, &unknown) || sent(server, "USER") {
			t.Fatalf("self-signed certificate: %v, %q", err, server.log())
		}
		config := &tls.Config{RootCAs: server.pool, ServerName: "127.0.0.1", MinVersion: tls.VersionTLS12}
		c, err := dialFTP(t.Context(), server.address, config, false)
		if err != nil {
			t.Fatalf("trusted certificate: %v", err)
		}
		c.Close()
	})
	t.Run("no TLS", func(t *testing.T) {
		server := newFakeFTP(t, func(f *fakeFTP) { f.noTLS = true })
		if _, _, err := ftpFiles(t, server, ftpExplicit).list(""); err == nil || sent(server, "USER") {
			t.Fatalf("fell back to plain text: %v, %q", err, server.log())
		}
	})
	t.Run("plain refused", func(t *testing.T) {
		server := newFakeFTP(t, nil)
		f := ftpFiles(t, server, ftpPlain)
		f.warn = func(context.Context) bool { return false }
		if _, _, err := f.list(""); !errors.Is(err, errLoginCanceled) || len(server.log()) != 0 {
			t.Fatalf("plain without consent: %v, %q", err, server.log())
		}
	})
	t.Run("cut upload", func(t *testing.T) {
		server := newFakeFTP(t, nil)
		f := ftpFiles(t, server, ftpExplicit)
		if err := os.WriteFile(filepath.Join(server.root, "a"), []byte("old"), 0o644); err != nil {
			t.Fatal(err)
		}
		cut := errors.New("cut")
		err := f.run("/a", func(c remoteClient) error {
			return c.Upload("/a", io.MultiReader(strings.NewReader("new"), iotest.ErrReader(cut)), 0)
		})
		left, _ := os.ReadDir(server.root)
		old, _ := os.ReadFile(filepath.Join(server.root, "a"))
		if !errors.Is(err, cut) || len(left) != 1 || string(old) != "old" {
			t.Fatalf("cut upload: %v, %v, %q", err, left, old)
		}
	})
	t.Run("wrong password", func(t *testing.T) {
		server := newFakeFTP(t, nil)
		f := ftpFiles(t, server, ftpExplicit)
		asked := 0
		f.ask = func(_ context.Context, prompt string, again bool) (string, bool) {
			asked++
			if asked == 1 {
				return "wrong", true
			}
			if !again || !strings.Contains(prompt, "QUSER@127.0.0.1") {
				t.Errorf("prompt %q, again %t", prompt, again)
			}
			return "secret", true
		}
		if _, _, err := f.list(""); err != nil || asked != 2 {
			t.Fatal(asked, err)
		}
	})
}

func TestParseFTPList(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	e, ok := parseFTPList("lrwxrwxrwx   1 root root  7 Dec 31 10:00 my  link -> target", now)
	if !ok || e.Name != "my  link" || !e.isLink() || time.Unix(int64(e.Modified), 0).UTC().Year() != 2025 {
		t.Fatalf("%t %+v", ok, e)
	}
	if e, ok = parseFTPList("-rw-------   1 QSECOFR  18 Mar 22 2019  spaced", now); !ok || e.Name != " spaced" || e.Size != 18 || e.Mode != modeFile|0o600 {
		t.Fatalf("%t %+v", ok, e)
	}
	if e, ok = parseFTPFacts("type=file;size=5;modify=20260101000000.5;UNIX.mode=0640; a;b", now); !ok || e.Name != "a;b" || e.Mode != modeFile|0o640 || e.Size != 5 {
		t.Fatalf("%t %+v", ok, e)
	}
	if _, ok = parseFTPList("QSYS 77824 02/03/09 19:20:32 *DIR QSYS.LIB/", now); ok {
		t.Fatal("native IBM i listing accepted")
	}
}

func TestMidrangeFileTargets(t *testing.T) {
	store, err := storage.OpenStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := &workspace{store: store}
	for _, raw := range []string{
		`{"id":"a","protocol":"5250","address":"host.example","port":992,"ssh_port":2222,"ftp_port":2121,"username":"me","ftp_security":"FTPS implicit"}`,
		`{"id":"b","protocol":"5250","address":"host.example","port":992}`,
	} {
		if _, err := w.saveCollection("hosts", []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	options, err := w.prepareFileTarget(fileTarget{Host: "a"})
	if err != nil || options.Destination != "me@host.example" || options.Port != 2222 || options.credentials[0] != "" ||
		!slices.Contains(options.sshArgs, "Port=2222") {
		t.Fatalf("SFTP: %v %+v", err, options)
	}
	// No user name is assumed, and the port is 22.
	if options, err = w.prepareFileTarget(fileTarget{Host: "b"}); err != nil || options.Destination != "host.example" || options.Port != 22 {
		t.Fatalf("default SFTP: %v %+v", err, options)
	}
	for _, test := range []struct {
		target  fileTarget
		address string
	}{
		{fileTarget{Host: "a", FTP: ftpImplicit}, "host.example:2121"},
		{fileTarget{Host: "b", FTP: ftpExplicit}, "host.example:21"},
		{fileTarget{Destination: "u@[::1]", FTP: ftpImplicit}, "[::1]:990"},
		{fileTarget{Destination: "host", Port: 2100, FTP: ftpPlain}, "host:2100"},
	} {
		ep, err := w.prepareFTP(test.target)
		if err != nil || ep.address != test.address || (ep.config == nil) != (test.target.FTP == ftpPlain) {
			t.Fatalf("%+v: %v %+v", test.target, err, ep)
		}
	}
	// Quick connect takes the port too.
	_, files, err := connectRequest(ftpExplicit, "me@host", strconv.Itoa(2121))
	if err != nil || *files != (fileTarget{Destination: "me@host", Port: 2121, FTP: ftpExplicit}) {
		t.Fatal(files, err)
	}
}

func TestQSYSOverwriteWarnsOfInPlaceWrite(t *testing.T) {
	a := newNativeApp(&workspace{ctx: t.Context(), sessions: make(map[string]*session)}, nil)
	for name, want := range map[string]bool{"/qsys.lib/A.LIB/B.FILE/C.MBR": true, "/home/me/a": false} {
		v := a.newFilesWindow(fileTarget{Destination: "me@host", FTP: ftpExplicit}, "host")
		remote, _ := fakeRemote(t) // no connecting, and no question about it
		v.session, v.right.files = remote, remote
		tt := ui.NewTester(v.view, 1100, 700)
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan struct{})
		go func() { defer close(done); _, _ = v.conflict(ctx, name) }()
		for range 500 {
			tt.Frame()
			if v.prompt.Peek() != nil {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		tt.Frame()
		p := v.prompt.Peek()
		if p == nil {
			t.Fatal("no question")
		}
		if got := slices.ContainsFunc(p.lines, func(l textLine) bool { return strings.Contains(l.text, "written in place") }); got != want {
			t.Errorf("%s: warned %t", name, got)
		}
		cancel()
		<-done
		tt.Close()
	}
}

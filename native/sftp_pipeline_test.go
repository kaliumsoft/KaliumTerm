package native

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math/rand"
	"net"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeSFTPServer is an in-memory SFTP server that answers any number of
// requests in a row, as a real one does, to test pipelined transfers.
type fakeSFTPServer struct {
	mu      sync.Mutex
	files   map[string][]byte
	modes   map[string]uint32
	handles map[string]string
	dirs    map[string]bool // folders, besides "/"
	links   map[string]bool // names listed as symbolic links
	missize map[string]int  // added to a file's reported size
	read    map[string]bool // folder handles already read
	posix   bool            // offers posix-rename@openssh.com
	sent    int             // file bytes returned by reads
	maxRead int             // the most a read returns; a real server may return less than asked
}

func startFakeSFTP(t *testing.T, maxRead int) (*sftpClient, *fakeSFTPServer) {
	t.Helper()
	return startFakeSFTPWith(t, &fakeSFTPServer{maxRead: maxRead})
}

func startFakeSFTPWith(t *testing.T, f *fakeSFTPServer) (*sftpClient, *fakeSFTPServer) {
	t.Helper()
	client, server := net.Pipe()
	f.files, f.modes, f.handles = map[string][]byte{}, map[string]uint32{}, map[string]string{}
	f.dirs, f.links, f.read = map[string]bool{}, map[string]bool{}, map[string]bool{}
	f.missize = map[string]int{}
	go f.serve(server)
	t.Cleanup(func() { client.Close() })
	c, err := newSFTPClient(client)
	if err != nil {
		t.Fatal(err)
	}
	return c, f
}

func (f *fakeSFTPServer) serve(conn io.ReadWriteCloser) {
	defer conn.Close()
	if _, _, err := readSFTPPacket(conn); err != nil {
		return
	}
	version := []byte{0, 0, 0, 3}
	if f.posix {
		version = sftpString(sftpString(sftpString(sftpString(version, "other@test"), "2"), posixRename), "1")
	}
	if writeSFTPPacket(conn, sftpVersion, version) != nil {
		return
	}
	for {
		kind, data, err := readSFTPPacket(conn)
		if err != nil {
			return
		}
		id := data[:4]
		reply, out := f.handle(kind, &sftpDecoder{remain: data[4:]})
		if writeSFTPPacket(conn, reply, append(append([]byte{}, id...), out...)) != nil {
			return
		}
	}
}

func (f *fakeSFTPServer) handle(kind byte, d *sftpDecoder) (byte, []byte) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status := func(code uint32) (byte, []byte) { return sftpStatus, sftpTestStatus(code, "") }
	switch kind {
	case sftpOpen:
		name := string(d.blob())
		flags := d.uint32()
		if flags&sftpCreate != 0 {
			f.files[name], f.modes[name] = nil, 0o644
		} else if _, ok := f.files[name]; !ok {
			return status(2)
		}
		handle := fmt.Sprint(len(f.handles))
		f.handles[handle] = name
		return sftpHandle, sftpString(nil, handle)
	case sftpRead:
		name := f.handles[string(d.blob())]
		offset, length := d.uint64(), int(d.uint32())
		data := f.files[name]
		if offset >= uint64(len(data)) {
			return status(1)
		}
		end := min(int(offset)+min(length, f.maxRead), len(data))
		f.sent += end - int(offset)
		return sftpData, sftpString(nil, string(data[offset:end]))
	case sftpWrite:
		name := f.handles[string(d.blob())]
		offset, data := int(d.uint64()), d.blob()
		file := f.files[name]
		if len(file) < offset+len(data) {
			file = append(file, make([]byte, offset+len(data)-len(file))...)
		}
		copy(file[offset:], data)
		f.files[name] = file
		return status(0)
	case sftpClose:
		return status(0)
	case sftpResolve:
		return sftpName, sftpTestName([]byte{0, 0, 0, 1}, path.Join("/", string(d.blob())), 0)
	case sftpOpenDir:
		name := string(d.blob())
		if name != "/" && !f.dirs[name] {
			return status(2)
		}
		handle := fmt.Sprint(len(f.handles))
		f.handles[handle] = name
		return sftpHandle, sftpString(nil, handle)
	case sftpReadDir:
		handle := string(d.blob())
		if f.read[handle] {
			return status(1)
		}
		f.read[handle] = true
		out, count := []byte{}, uint32(0)
		add := func(name string, mode uint32, size int) {
			if dir, base := path.Split(name); path.Clean(dir) == f.handles[handle] {
				out = sftpString(sftpString(out, base), "")
				out = binary.BigEndian.AppendUint64(binary.BigEndian.AppendUint32(out, 5), uint64(size))
				out = binary.BigEndian.AppendUint32(out, mode)
				count++
			}
		}
		for name := range f.dirs {
			add(name, modeDir|0o755, 0)
		}
		for name, data := range f.files {
			add(name, modeFile|f.modes[name], len(data)+f.missize[name])
		}
		for name := range f.links {
			add(name, modeLink|0o777, 0)
		}
		if count == 0 {
			return status(1)
		}
		return sftpName, append(binary.BigEndian.AppendUint32(nil, count), out...)
	case sftpMakeDir:
		f.dirs[string(d.blob())] = true
		return status(0)
	case sftpRmDir:
		delete(f.dirs, string(d.blob()))
		return status(0)
	case sftpStat, sftpLstat:
		name := string(d.blob())
		if f.dirs[name] || f.links[name] {
			mode := uint32(modeDir | 0o755)
			if f.links[name] {
				mode = modeLink | 0o777
			}
			return sftpAttrs, binary.BigEndian.AppendUint32([]byte{0, 0, 0, 4}, mode)
		}
		data, ok := f.files[name]
		if !ok {
			return status(2)
		}
		out := binary.BigEndian.AppendUint32(nil, 5) // size and permissions
		out = binary.BigEndian.AppendUint64(out, uint64(len(data)+f.missize[name]))
		return sftpAttrs, binary.BigEndian.AppendUint32(out, 0o100000|f.modes[name])
	case sftpSetStat:
		name := string(d.blob())
		d.uint32()
		f.modes[name] = d.uint32()
		return status(0)
	case sftpRename:
		from, to := string(d.blob()), string(d.blob())
		if _, taken := f.files[to]; taken {
			return status(4) // plain SFTP rename refuses an existing target
		}
		f.files[to], f.modes[to] = f.files[from], f.modes[from]
		delete(f.files, from)
		return status(0)
	case sftpExtended:
		if string(d.blob()) != posixRename || !f.posix {
			return status(8)
		}
		from, to := string(d.blob()), string(d.blob())
		f.files[to], f.modes[to] = f.files[from], f.modes[from]
		delete(f.files, from)
		return status(0)
	case sftpRemove:
		name := string(d.blob())
		delete(f.files, name)
		delete(f.links, name)
		return status(0)
	}
	return status(8)
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.New(rand.NewSource(1)).Read(b)
	return b
}

func TestSFTPPipelinedDownload(t *testing.T) {
	// 40 chunks and a bit: more than the window. Short reads (10000 bytes)
	// make the client ask again from where the data stopped.
	for name, maxRead := range map[string]int{"full chunks": sftpChunkSize, "short reads": 10000} {
		t.Run(name, func(t *testing.T) {
			c, server := startFakeSFTP(t, maxRead)
			want := randomBytes(40*sftpChunkSize + 123)
			server.files["/big"] = want
			var got bytes.Buffer
			if err := c.Download("/big", &got); err != nil || !bytes.Equal(got.Bytes(), want) {
				t.Fatalf("downloaded %d of %d bytes, err=%v", got.Len(), len(want), err)
			}
			server.mu.Lock()
			defer server.mu.Unlock()
			if server.sent > 2*len(want) {
				t.Fatalf("the server sent %d bytes for a file of %d", server.sent, len(want))
			}
		})
	}
}

func TestSFTPPipelinedUploadKeepsMode(t *testing.T) {
	c, server := startFakeSFTP(t, sftpChunkSize)
	want := randomBytes(70*sftpChunkSize + 5)
	if err := c.Upload("/new", bytes.NewReader(want), 0); err != nil || !bytes.Equal(server.files["/new"], want) {
		t.Fatalf("new file: %d bytes, err=%v", len(server.files["/new"]), err)
	}
	server.files["/script"], server.modes["/script"] = []byte("old"), 0o755
	if err := c.Upload("/script", bytes.NewReader(want), 0); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(server.files["/script"], want) || server.modes["/script"] != 0o755 {
		t.Fatalf("replaced file: %d bytes, mode %o", len(server.files["/script"]), server.modes["/script"])
	}
	for name := range server.files {
		if name != "/new" && name != "/script" {
			t.Fatalf("left behind %s", name)
		}
	}
}

// A failed login shows ssh's own reason, not the EOF that follows from it.
func TestFileSessionShowsWhySSHFailed(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in for ssh is a shell script")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\necho banner >&2\necho 'me@example.test: Permission denied (publickey,password).' >&2\nexit 255\n"
	if err := os.WriteFile(filepath.Join(dir, "ssh"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	f := (&workspace{ctx: context.Background()}).newFileSession(context.Background(), fileTarget{Destination: "me@example.test"})
	defer f.Close()
	_, _, err := f.list("")
	if err == nil || !strings.Contains(err.Error(), "Permission denied (publickey,password)") {
		t.Fatalf("got %v", err)
	}
}

// A lost connection can leave the old file set aside; later uploads work,
// and a file that exists only there is kept.
func TestUploadOverLeftoverBackup(t *testing.T) {
	const name, backup = "/app.conf", "/app.conf.kaliumterm.part.old"
	for _, posix := range []bool{false, true} {
		c, server := startFakeSFTPWith(t, &fakeSFTPServer{posix: posix, maxRead: sftpChunkSize})
		if c.posixRename != posix {
			t.Fatalf("posix rename %v, want %v", c.posixRename, posix)
		}
		server.files[name], server.files[backup] = []byte("v1"), []byte("older")
		if err := c.Upload(name, strings.NewReader("v2"), 0); err != nil || string(server.files[name]) != "v2" {
			t.Fatalf("posix %v: %v, %q", posix, err, server.files)
		}
		server.files[backup] = []byte("only copy")
		delete(server.files, name)
		if err := c.Upload(name, strings.NewReader("v3"), 0); err != nil || string(server.files[backup]) != "only copy" {
			t.Fatalf("posix %v, new file: %v, %q", posix, err, server.files)
		}
	}
}

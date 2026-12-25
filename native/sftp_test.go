package native

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"strings"
	"testing"
	"time"
)

type sftpTestExchange struct {
	request, response byte
	input, output     []byte
}

func startSFTPTestPeer(t *testing.T, exchanges []sftpTestExchange) *sftpClient {
	t.Helper()
	client, server := net.Pipe()
	t.Cleanup(func() { _ = client.Close() })
	for _, connection := range []net.Conn{client, server} {
		if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() {
		defer server.Close()
		done <- runSFTPTestPeer(server, exchanges)
	}()
	t.Cleanup(func() {
		_ = client.Close()
		if err := <-done; err != nil {
			t.Errorf("test peer: %v", err)
		}
	})
	sftp, err := newSFTPClient(client)
	if err != nil {
		t.Fatal(err)
	}
	sftp.window = 1 // the scripted peer answers one request at a time
	return sftp
}

func runSFTPTestPeer(server net.Conn, exchanges []sftpTestExchange) error {
	kind, data, err := readSFTPPacket(server)
	if err != nil {
		return err
	}
	if kind != sftpInit || !bytes.Equal(data, []byte{0, 0, 0, 3}) {
		return fmt.Errorf("invalid SFTP handshake packet")
	}
	if err := writeSFTPPacket(server, sftpVersion, []byte{0, 0, 0, 3}); err != nil {
		return err
	}
	for i, exchange := range exchanges {
		kind, data, err := readSFTPPacket(server)
		if err != nil {
			return err
		}
		if len(data) < 4 || kind != exchange.request || binary.BigEndian.Uint32(data) != uint32(i+1) ||
			!bytes.Equal(data[4:], exchange.input) {
			return fmt.Errorf("request %d type %d payload mismatch: expected type %d", i+1, kind, exchange.request)
		}
		if err := writeSFTPPacket(server, exchange.response, append(data[:4:4], exchange.output...)); err != nil {
			return err
		}
	}
	return nil
}

func sftpTestStatus(code uint32, message string) []byte {
	out := binary.BigEndian.AppendUint32(nil, code)
	return sftpString(sftpString(out, message), "")
}

func sftpTestName(out []byte, name string, mode uint32) []byte {
	out = sftpString(sftpString(out, name), "")
	out = binary.BigEndian.AppendUint32(out, 4)
	return binary.BigEndian.AppendUint32(out, mode)
}

func TestSFTPFileOperations(t *testing.T) {
	success := sftpTestStatus(0, "OK")
	eof := sftpTestStatus(1, "EOF")
	handle := sftpString(nil, "handle")
	root := sftpTestName([]byte{0, 0, 0, 1}, "/home", 0o40000)
	names := sftpTestName([]byte{0, 0, 0, 3}, ".", 0o40000)
	names = sftpTestName(names, "documents", 0o40755)
	names = sftpTestName(names, "notes.txt", 0o100644)
	file := sftpString(nil, "/home/notes.txt")
	directory := sftpString(nil, "/home/new")
	open := append(append([]byte{}, file...), 0, 0, 0, 1, 0, 0, 0, 0)
	part := sftpString(nil, "/home/notes.txt.kaliumterm.part")
	create := append(append([]byte{}, part...), 0, 0, 0, 26, 0, 0, 0, 0)
	firstRead := binary.BigEndian.AppendUint64(append([]byte{}, handle...), 0)
	firstRead = binary.BigEndian.AppendUint32(firstRead, sftpChunkSize)
	secondRead := binary.BigEndian.AppendUint64(append([]byte{}, handle...), 5)
	secondRead = binary.BigEndian.AppendUint32(secondRead, 4096) // smaller, after a short read
	write := binary.BigEndian.AppendUint64(append([]byte{}, handle...), 0)
	write = sftpString(write, "report")
	stat := binary.BigEndian.AppendUint32(nil, 13)
	stat = binary.BigEndian.AppendUint64(stat, 5)
	stat = binary.BigEndian.AppendUint32(stat, 0o100644)
	stat = binary.BigEndian.AppendUint32(stat, 123)
	stat = binary.BigEndian.AppendUint32(stat, 456)
	exchanges := []sftpTestExchange{
		{sftpResolve, sftpName, sftpString(nil, "."), root},
		{sftpOpenDir, sftpHandle, sftpString(nil, "/home"), handle},
		{sftpReadDir, sftpName, handle, names},
		{sftpReadDir, sftpStatus, handle, eof},
		{sftpClose, sftpStatus, handle, success},
		{sftpStat, sftpAttrs, file, stat},
		{sftpOpen, sftpHandle, open, handle},
		{sftpRead, sftpData, firstRead, sftpString(nil, "hello")},
		{sftpRead, sftpStatus, secondRead, eof},
		{sftpClose, sftpStatus, handle, success},
		{sftpStat, sftpAttrs, file, stat},
		{sftpOpen, sftpHandle, create, handle},
		{sftpWrite, sftpStatus, write, success},
		{sftpClose, sftpStatus, handle, success},
		{sftpSetStat, sftpStatus, binary.BigEndian.AppendUint32(binary.BigEndian.AppendUint32(append([]byte{}, part...), 4), 0o644), success},
		{sftpRename, sftpStatus, sftpString(append([]byte{}, part...), "/home/notes.txt"), success},
		{sftpMakeDir, sftpStatus, append(append([]byte{}, directory...), 0, 0, 0, 0), success},
		{sftpRename, sftpStatus, sftpString(append([]byte{}, file...), "/home/new/notes.txt"), success},
		{sftpRemove, sftpStatus, sftpString(nil, "/home/new/notes.txt"), success},
		{sftpRmDir, sftpStatus, directory, success},
		{sftpStat, sftpStatus, file, sftpTestStatus(2, "No such file")},
	}
	client := startSFTPTestPeer(t, exchanges)
	if name, err := client.RealPath("."); err != nil || name != "/home" {
		t.Fatalf("real path %q, err=%v", name, err)
	}
	entries, err := client.List("/home")
	if err != nil || len(entries) != 2 || !entries[0].IsDir || entries[1].Name != "notes.txt" || entries[1].IsDir {
		t.Fatalf("list %+v, err=%v", entries, err)
	}
	info, err := client.Stat("/home/notes.txt")
	if err != nil || info.Size != 5 || info.Modified != 456 {
		t.Fatalf("stat %+v, err=%v", info, err)
	}
	var data bytes.Buffer
	if err := client.Download("/home/notes.txt", &data); err != nil || data.String() != "hello" {
		t.Fatalf("download %q, err=%v", data.String(), err)
	}
	if err := client.Upload("/home/notes.txt", strings.NewReader("report"), 0); err != nil {
		t.Fatal(err)
	}
	if err := client.Mkdir("/home/new"); err != nil {
		t.Fatal(err)
	}
	if err := client.Rename("/home/notes.txt", "/home/new/notes.txt"); err != nil {
		t.Fatal(err)
	}
	if err := client.Remove("/home/new/notes.txt", false); err != nil {
		t.Fatal(err)
	}
	if err := client.Remove("/home/new", true); err != nil {
		t.Fatal(err)
	}
	if _, err := client.Stat("/home/notes.txt"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("missing file err=%v", err)
	}
}

func TestSFTPRejectsMalformedResponses(t *testing.T) {
	if _, _, err := readSFTPPacket(bytes.NewReader([]byte{255, 255, 255, 255})); err == nil {
		t.Fatal("oversized SFTP packet accepted")
	}
	if _, err := decodeSFTPNames(&sftpDecoder{remain: []byte{255, 255, 255, 255, 0}}); err == nil {
		t.Fatal("oversized SFTP directory entry count accepted")
	}
	if _, err := decodeSFTPHandle(&sftpDecoder{remain: []byte{0, 0, 0, 10, 'h'}}); err == nil {
		t.Fatal("truncated SFTP handle accepted")
	}
}

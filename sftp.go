package main

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"strings"
	"sync"
)

// SFTP v3 over the authenticated SSH subsystem (draft-ietf-secsh-filexfer-02).
const (
	sftpInit    = 1
	sftpVersion = 2
	sftpOpen    = 3
	sftpClose   = 4
	sftpRead    = 5
	sftpWrite   = 6
	sftpOpenDir = 11
	sftpReadDir = 12
	sftpRemove  = 13
	sftpMakeDir = 14
	sftpRmDir   = 15
	sftpResolve = 16
	sftpStat    = 17
	sftpRename  = 18

	sftpStatus = 101
	sftpHandle = 102
	sftpData   = 103
	sftpName   = 104
	sftpAttrs  = 105

	sftpReadOnly = 1
	sftpWritable = 2
	sftpCreate   = 8
	sftpTruncate = 16

	sftpVersionNumber = 3
	sftpChunkSize     = 32 * 1024
	sftpMaxPacket     = 256 * 1024
)

type sftpEntry struct {
	Name     string `json:"name"`
	Size     uint64 `json:"size"`
	Mode     uint32 `json:"mode"`
	Modified uint32 `json:"modified"`
	IsDir    bool   `json:"is_dir"`
}

type sftpClient struct {
	wire    io.ReadWriter
	mu      sync.Mutex
	nextID  uint32
	wireErr error
	// onProgress runs after each completed request.
	onProgress func()
}

func newSFTPClient(wire io.ReadWriter) (*sftpClient, error) {
	if err := writeSFTPPacket(wire, sftpInit, binary.BigEndian.AppendUint32(nil, sftpVersionNumber)); err != nil {
		return nil, fmt.Errorf("send SFTP startup packet: %w", err)
	}
	kind, payload, err := readSFTPPacket(wire)
	if err != nil {
		return nil, fmt.Errorf("read SFTP startup response: %w", err)
	}
	if kind != sftpVersion || len(payload) < 4 || binary.BigEndian.Uint32(payload) != sftpVersionNumber {
		return nil, errors.New("server did not negotiate SFTP version 3")
	}
	return &sftpClient{wire: wire}, nil
}

func writeSFTPPacket(w io.Writer, kind byte, payload []byte) error {
	if len(payload) >= sftpMaxPacket {
		return errors.New("SFTP request exceeds the packet size limit")
	}
	packet := binary.BigEndian.AppendUint32(make([]byte, 0, len(payload)+5), uint32(len(payload)+1))
	packet = append(append(packet, kind), payload...)
	n, err := w.Write(packet)
	if err == nil && n != len(packet) {
		err = io.ErrShortWrite
	}
	return err
}

func readSFTPPacket(r io.Reader) (byte, []byte, error) {
	var header [4]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return 0, nil, err
	}
	length := binary.BigEndian.Uint32(header[:])
	if length == 0 || length > sftpMaxPacket {
		return 0, nil, errors.New("invalid SFTP packet length")
	}
	packet := make([]byte, length)
	if _, err := io.ReadFull(r, packet); err != nil {
		return 0, nil, err
	}
	return packet[0], packet[1:], nil
}

type sftpDecoder struct {
	remain []byte
	err    error
}

func (d *sftpDecoder) consume(count uint32) []byte {
	if d.err != nil {
		return nil
	}
	if uint64(count) > uint64(len(d.remain)) {
		d.err = errors.New("truncated SFTP response")
		return nil
	}
	part := d.remain[:count]
	d.remain = d.remain[count:]
	return part
}

func (d *sftpDecoder) uint32() uint32 {
	if part := d.consume(4); part != nil {
		return binary.BigEndian.Uint32(part)
	}
	return 0
}

func (d *sftpDecoder) uint64() uint64 {
	if part := d.consume(8); part != nil {
		return binary.BigEndian.Uint64(part)
	}
	return 0
}

func (d *sftpDecoder) blob() []byte {
	return d.consume(d.uint32())
}

func (d *sftpDecoder) finish() error {
	if d.err != nil {
		return d.err
	}
	if len(d.remain) != 0 {
		return errors.New("unexpected data at end of SFTP response")
	}
	return nil
}

func sftpString(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

func sftpPath(name string) ([]byte, error) {
	if name == "" || len(name) > 32768 || strings.IndexByte(name, 0) >= 0 {
		return nil, errors.New("invalid SFTP path")
	}
	return sftpString(nil, name), nil
}

type sftpStatusError struct {
	code    uint32
	message string
}

func (e *sftpStatusError) Error() string {
	if e.message != "" {
		return fmt.Sprintf("SFTP status %d: %s", e.code, e.message)
	}
	return fmt.Sprintf("SFTP status %d", e.code)
}

func (e *sftpStatusError) Is(err error) bool {
	return (e.code == 1 && err == io.EOF) ||
		(e.code == 2 && err == fs.ErrNotExist) ||
		(e.code == 3 && err == fs.ErrPermission)
}

func (c *sftpClient) request(kind byte, payload []byte, want byte) (*sftpDecoder, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wireErr != nil {
		return nil, c.wireErr
	}
	c.nextID++
	id := c.nextID
	request := binary.BigEndian.AppendUint32(make([]byte, 0, len(payload)+4), id)
	if err := writeSFTPPacket(c.wire, kind, append(request, payload...)); err != nil {
		c.wireErr = err
		return nil, err
	}
	actual, response, err := readSFTPPacket(c.wire)
	if err != nil {
		c.wireErr = err
		return nil, err
	}
	if c.onProgress != nil {
		c.onProgress()
	}
	decoder := &sftpDecoder{remain: response}
	if responseID := decoder.uint32(); decoder.err != nil || responseID != id {
		c.wireErr = errors.New("SFTP response did not match its request")
		return nil, c.wireErr
	}
	if actual == sftpStatus {
		code := decoder.uint32()
		message := string(decoder.blob())
		_ = decoder.blob() // Language tag.
		if err := decoder.finish(); err != nil {
			return nil, err
		}
		if code != 0 {
			return nil, &sftpStatusError{code: code, message: message}
		}
		if want != sftpStatus {
			return nil, errors.New("SFTP server returned success without the requested data")
		}
	} else if actual != want {
		return nil, fmt.Errorf("unexpected SFTP response type %d", actual)
	}
	return decoder, nil
}

func (c *sftpClient) pathRequest(kind byte, name string, want byte) (*sftpDecoder, error) {
	payload, err := sftpPath(name)
	if err != nil {
		return nil, err
	}
	return c.request(kind, payload, want)
}

func decodeSFTPAttrs(d *sftpDecoder, name string) sftpEntry {
	entry := sftpEntry{Name: name}
	flags := d.uint32()
	if flags&1 != 0 {
		entry.Size = d.uint64()
	}
	if flags&2 != 0 {
		_ = d.uint32() // uid
		_ = d.uint32() // gid
	}
	if flags&4 != 0 {
		entry.Mode = d.uint32()
		entry.IsDir = entry.Mode&0o170000 == 0o40000
	}
	if flags&8 != 0 {
		_ = d.uint32() // accessed
		entry.Modified = d.uint32()
	}
	if flags&0x80000000 != 0 {
		count := d.uint32()
		if uint64(count)*8 > uint64(len(d.remain)) {
			d.err = errors.New("invalid SFTP attribute count")
		}
		for i := uint32(0); i < count && d.err == nil; i++ {
			_ = d.blob()
			_ = d.blob()
		}
	}
	return entry
}

func decodeSFTPNames(d *sftpDecoder) ([]sftpEntry, error) {
	count := d.uint32()
	// Each entry needs at least two string lengths and the attributes mask.
	if uint64(count)*12 > uint64(len(d.remain)) {
		return nil, errors.New("invalid SFTP name count")
	}
	entries := make([]sftpEntry, 0, count)
	for i := uint32(0); i < count && d.err == nil; i++ {
		name := string(d.blob())
		_ = d.blob() // Human-readable listing.
		entries = append(entries, decodeSFTPAttrs(d, name))
	}
	return entries, d.finish()
}

func (c *sftpClient) Stat(name string) (sftpEntry, error) {
	d, err := c.pathRequest(sftpStat, name, sftpAttrs)
	if err != nil {
		return sftpEntry{}, err
	}
	entry := decodeSFTPAttrs(d, path.Base(name))
	return entry, d.finish()
}

func (c *sftpClient) RealPath(name string) (string, error) {
	d, err := c.pathRequest(sftpResolve, name, sftpName)
	if err != nil {
		return "", err
	}
	names, err := decodeSFTPNames(d)
	if err != nil {
		return "", err
	}
	if len(names) != 1 || names[0].Name == "" {
		return "", errors.New("server did not return a canonical SFTP path")
	}
	return names[0].Name, nil
}

func decodeSFTPHandle(d *sftpDecoder) (string, error) {
	raw := d.blob()
	if len(raw) > 256 {
		return "", errors.New("invalid SFTP handle size")
	}
	return string(raw), d.finish()
}

func (c *sftpClient) closeHandle(handle string) error {
	_, err := c.request(sftpClose, sftpString(nil, handle), sftpStatus)
	return err
}

func (c *sftpClient) List(name string) (entries []sftpEntry, err error) {
	d, err := c.pathRequest(sftpOpenDir, name, sftpHandle)
	if err != nil {
		return nil, err
	}
	handle, err := decodeSFTPHandle(d)
	if err != nil {
		return nil, err
	}
	defer func() { err = errors.Join(err, c.closeHandle(handle)) }()
	entries = []sftpEntry{}
	total := 0
	for {
		d, err := c.request(sftpReadDir, sftpString(nil, handle), sftpName)
		if errors.Is(err, io.EOF) {
			return entries, nil
		}
		if err != nil {
			return nil, err
		}
		batch, err := decodeSFTPNames(d)
		if err != nil {
			return nil, err
		}
		total += len(batch)
		if len(batch) == 0 || total > 100_000 {
			return nil, errors.New("invalid or oversized SFTP directory listing")
		}
		for _, entry := range batch {
			// A directory listing provides file names, not paths.
			if entry.Name != "" && entry.Name != "." && entry.Name != ".." && !strings.ContainsAny(entry.Name, "/\x00") {
				entries = append(entries, entry)
			}
		}
	}
}

func (c *sftpClient) openFile(name string, flags uint32) (string, error) {
	payload, err := sftpPath(name)
	if err != nil {
		return "", err
	}
	payload = binary.BigEndian.AppendUint32(payload, flags)
	payload = binary.BigEndian.AppendUint32(payload, 0) // Empty attribute mask.
	d, err := c.request(sftpOpen, payload, sftpHandle)
	if err != nil {
		return "", err
	}
	return decodeSFTPHandle(d)
}

func (c *sftpClient) Download(name string, dst io.Writer) (err error) {
	handle, err := c.openFile(name, sftpReadOnly)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.closeHandle(handle)) }()
	var offset uint64
	for {
		payload := binary.BigEndian.AppendUint64(sftpString(nil, handle), offset)
		payload = binary.BigEndian.AppendUint32(payload, sftpChunkSize)
		d, err := c.request(sftpRead, payload, sftpData)
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		data := d.blob()
		if err := d.finish(); err != nil {
			return err
		}
		if len(data) == 0 || len(data) > sftpChunkSize {
			return errors.New("invalid SFTP read size")
		}
		n, err := dst.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
		offset += uint64(n)
	}
}

// Upload writes a sibling file and moves it over name once complete, so a
// failed upload leaves the existing file untouched. A cancelled connection
// can still leave the ".part" file behind.
func (c *sftpClient) Upload(name string, src io.Reader) error {
	// shortcut: a fixed temp name, so two simultaneous uploads of one file collide.
	tmp := name + ".kyroterm.part"
	if err := c.write(tmp, src); err != nil {
		_ = c.Remove(tmp, false)
		return err
	}
	err := c.Rename(tmp, name)
	if err == nil {
		return nil
	}
	// Plain SFTP rename refuses an existing target: set the old file aside.
	backup := tmp + ".old"
	if c.Rename(name, backup) != nil {
		_ = c.Remove(tmp, false)
		return err
	}
	if err := c.Rename(tmp, name); err != nil {
		_ = c.Rename(backup, name)
		_ = c.Remove(tmp, false)
		return err
	}
	_ = c.Remove(backup, false)
	return nil
}

func (c *sftpClient) write(name string, src io.Reader) (err error) {
	handle, err := c.openFile(name, sftpWritable|sftpCreate|sftpTruncate)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.closeHandle(handle)) }()
	buf := make([]byte, sftpChunkSize)
	var offset uint64
	for {
		n, readErr := io.ReadFull(src, buf)
		if n > 0 {
			payload := binary.BigEndian.AppendUint64(sftpString(nil, handle), offset)
			payload = binary.BigEndian.AppendUint32(payload, uint32(n))
			if _, err := c.request(sftpWrite, append(payload, buf[:n]...), sftpStatus); err != nil {
				return err
			}
			offset += uint64(n)
		}
		switch readErr {
		case io.EOF, io.ErrUnexpectedEOF:
			return nil
		case nil:
		default:
			return readErr
		}
	}
}

func (c *sftpClient) Mkdir(name string) error {
	payload, err := sftpPath(name)
	if err != nil {
		return err
	}
	_, err = c.request(sftpMakeDir, binary.BigEndian.AppendUint32(payload, 0), sftpStatus)
	return err
}

func (c *sftpClient) Remove(name string, isDir bool) error {
	kind := byte(sftpRemove)
	if isDir {
		kind = sftpRmDir
	}
	_, err := c.pathRequest(kind, name, sftpStatus)
	return err
}

func (c *sftpClient) Rename(oldName, newName string) error {
	oldPath, err := sftpPath(oldName)
	if err != nil {
		return err
	}
	newPath, err := sftpPath(newName)
	if err != nil {
		return err
	}
	_, err = c.request(sftpRename, append(oldPath, newPath...), sftpStatus)
	return err
}

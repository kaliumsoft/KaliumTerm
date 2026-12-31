package native

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"slices"
	"strings"
	"sync"

	"kaliumterm/i18n"
)

// SFTP v3 over the authenticated SSH subsystem (draft-ietf-secsh-filexfer-02).
const (
	sftpInit     = 1
	sftpVersion  = 2
	sftpOpen     = 3
	sftpClose    = 4
	sftpRead     = 5
	sftpWrite    = 6
	sftpOpenDir  = 11
	sftpReadDir  = 12
	sftpRemove   = 13
	sftpMakeDir  = 14
	sftpRmDir    = 15
	sftpResolve  = 16
	sftpLstat    = 7
	sftpStat     = 17
	sftpSetStat  = 9
	sftpRename   = 18
	sftpExtended = 200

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
	// sftpWindow chunks in flight keep a high-latency link busy: 1 MiB.
	sftpWindow    = 32
	sftpMaxPacket = 256 * 1024
)

type sftpEntry struct {
	sizeKnown bool
	Name      string `json:"name"`
	Size      uint64 `json:"size"`
	Mode      uint32 `json:"mode"`
	Modified  uint32 `json:"modified"`
	IsDir     bool   `json:"is_dir"`
	Owner     string `json:"-"` // as the server numbers it; empty for local files
}

type sftpClient struct {
	wire io.ReadWriter
	// wmu orders requests onto the wire, so ids leave in order.
	wmu    sync.Mutex
	nextID uint32
	// mu guards pending and wireErr; the reader goroutine needs it while a
	// request may be blocked writing, so it is never held across a write.
	mu      sync.Mutex
	pending map[uint32]chan sftpReply
	wireErr error
	// window is how many reads or writes of a transfer may be in flight.
	window int
	// posixRename is set when the server can rename over an existing file.
	posixRename bool
	// onProgress runs after each response arrives.
	onProgress func()
}

type sftpReply struct {
	kind byte
	data []byte
	err  error
}

func newSFTPClient(wire io.ReadWriter) (*sftpClient, error) {
	if err := writeSFTPPacket(wire, sftpInit, binary.BigEndian.AppendUint32(nil, sftpVersionNumber)); err != nil {
		return nil, fmt.Errorf(i18n.T("send SFTP startup packet: %w"), err)
	}
	kind, payload, err := readSFTPPacket(wire)
	if err != nil {
		return nil, fmt.Errorf(i18n.T("read SFTP startup response: %w"), err)
	}
	if kind != sftpVersion || len(payload) < 4 || binary.BigEndian.Uint32(payload) != sftpVersionNumber {
		return nil, errors.New(i18n.T("server did not negotiate SFTP version 3"))
	}
	c := &sftpClient{wire: wire, pending: map[uint32]chan sftpReply{}, window: sftpWindow}
	for d := (&sftpDecoder{remain: payload[4:]}); len(d.remain) > 0 && d.err == nil; {
		name, version := string(d.blob()), string(d.blob())
		c.posixRename = c.posixRename || name == posixRename && version == "1"
	}
	go c.readLoop()
	return c, nil
}

// readLoop hands each response to the request waiting for it. It ends, and
// fails every waiting request, when the wire does.
func (c *sftpClient) readLoop() {
	for {
		kind, data, err := readSFTPPacket(c.wire)
		if err == nil && len(data) < 4 {
			err = errors.New(i18n.T("truncated SFTP response"))
		}
		if err != nil {
			c.fail(err)
			return
		}
		id := binary.BigEndian.Uint32(data)
		c.mu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if ch == nil {
			c.fail(errors.New(i18n.T("SFTP response did not match its request")))
			return
		}
		ch <- sftpReply{kind: kind, data: data[4:]}
		if c.onProgress != nil {
			c.onProgress()
		}
	}
}

func (c *sftpClient) fail(err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.wireErr == nil {
		c.wireErr = err
	}
	for id, ch := range c.pending {
		ch <- sftpReply{err: c.wireErr}
		delete(c.pending, id)
	}
}

// broken reports whether the connection has failed and cannot be reused.
func (c *sftpClient) broken() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.wireErr != nil
}

func writeSFTPPacket(w io.Writer, kind byte, payload []byte) error {
	if len(payload) >= sftpMaxPacket {
		return errors.New(i18n.T("SFTP request exceeds the packet size limit"))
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
		return 0, nil, errors.New(i18n.T("invalid SFTP packet length"))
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
		d.err = errors.New(i18n.T("truncated SFTP response"))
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
		return errors.New(i18n.T("unexpected data at end of SFTP response"))
	}
	return nil
}

func sftpString(dst []byte, value string) []byte {
	dst = binary.BigEndian.AppendUint32(dst, uint32(len(value)))
	return append(dst, value...)
}

func sftpPath(name string) ([]byte, error) {
	if name == "" || len(name) > 32768 || strings.IndexByte(name, 0) >= 0 {
		return nil, errors.New(i18n.T("invalid SFTP path"))
	}
	return sftpString(nil, name), nil
}

type sftpStatusError struct {
	code    uint32
	message string
}

func (e *sftpStatusError) Error() string {
	if e.message != "" {
		return i18n.T("SFTP status %d: %s", e.code, e.message)
	}
	return i18n.T("SFTP status %d", e.code)
}

func (e *sftpStatusError) Is(err error) bool {
	return (e.code == 1 && err == io.EOF) ||
		(e.code == 2 && err == fs.ErrNotExist) ||
		(e.code == 3 && err == fs.ErrPermission)
}

// send queues a request and returns where its response will arrive.
func (c *sftpClient) send(kind byte, payload []byte) (<-chan sftpReply, error) {
	c.wmu.Lock()
	defer c.wmu.Unlock()
	ch := make(chan sftpReply, 1)
	c.mu.Lock()
	if c.wireErr != nil {
		defer c.mu.Unlock()
		return nil, c.wireErr
	}
	c.nextID++
	id := c.nextID
	c.pending[id] = ch
	c.mu.Unlock()
	request := binary.BigEndian.AppendUint32(make([]byte, 0, len(payload)+4), id)
	if err := writeSFTPPacket(c.wire, kind, append(request, payload...)); err != nil {
		c.fail(err)
		return nil, err
	}
	return ch, nil
}

func (c *sftpClient) request(kind byte, payload []byte, want byte) (*sftpDecoder, error) {
	ch, err := c.send(kind, payload)
	if err != nil {
		return nil, err
	}
	return parseSFTPReply(<-ch, want)
}

// parseSFTPReply checks a response for the type the request expects, and
// turns an error status into an error.
func parseSFTPReply(reply sftpReply, want byte) (*sftpDecoder, error) {
	if reply.err != nil {
		return nil, reply.err
	}
	decoder := &sftpDecoder{remain: reply.data}
	if reply.kind == sftpStatus {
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
			return nil, errors.New(i18n.T("SFTP server returned success without the requested data"))
		}
	} else if reply.kind != want {
		return nil, fmt.Errorf(i18n.T("unexpected SFTP response type %d"), reply.kind)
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
		entry.sizeKnown = true
	}
	if flags&2 != 0 {
		uid, gid := d.uint32(), d.uint32()
		entry.Owner = i18n.T("user %d, group %d", uid, gid)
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
			d.err = errors.New(i18n.T("invalid SFTP attribute count"))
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
		return nil, errors.New(i18n.T("invalid SFTP name count"))
	}
	entries := make([]sftpEntry, 0, count)
	for i := uint32(0); i < count && d.err == nil; i++ {
		name := string(d.blob())
		_ = d.blob() // Human-readable listing.
		entries = append(entries, decodeSFTPAttrs(d, name))
	}
	return entries, d.finish()
}

// Stat describes what name leads to; Lstat describes a link itself.
func (c *sftpClient) Stat(name string) (sftpEntry, error)  { return c.stat(sftpStat, name) }
func (c *sftpClient) Lstat(name string) (sftpEntry, error) { return c.stat(sftpLstat, name) }

func (c *sftpClient) stat(kind byte, name string) (sftpEntry, error) {
	d, err := c.pathRequest(kind, name, sftpAttrs)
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
		return "", errors.New(i18n.T("server did not return a canonical SFTP path"))
	}
	return names[0].Name, nil
}

func decodeSFTPHandle(d *sftpDecoder) (string, error) {
	raw := d.blob()
	if len(raw) > 256 {
		return "", errors.New(i18n.T("invalid SFTP handle size"))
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
			return nil, errors.New(i18n.T("invalid or oversized SFTP directory listing"))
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

// Download copies the file to dst. Reads are pipelined: a window of chunk
// requests is outstanding, and answers are written out in order.
func (c *sftpClient) Download(name string, dst io.Writer) (err error) {
	handle, err := c.openFile(name, sftpReadOnly)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, c.closeHandle(handle)) }()
	var queue []<-chan sftpReply
	var next, offset uint64 // next to request, next to write
	chunk := sftpChunkSize  // bytes asked for at a time
	for {
		for len(queue) < c.window {
			payload := binary.BigEndian.AppendUint64(sftpString(nil, handle), next)
			payload = binary.BigEndian.AppendUint32(payload, uint32(chunk))
			ch, err := c.send(sftpRead, payload)
			if err != nil {
				return err
			}
			queue = append(queue, ch)
			next += uint64(chunk)
		}
		head := queue[0]
		queue = queue[1:]
		d, err := parseSFTPReply(<-head, sftpData)
		if errors.Is(err, io.EOF) {
			return nil // later reads are past the end; their answers are dropped
		}
		if err != nil {
			return err
		}
		data := d.blob()
		if err := d.finish(); err != nil {
			return err
		}
		if len(data) == 0 || len(data) > chunk {
			return errors.New(i18n.T("invalid SFTP read size"))
		}
		n, err := dst.Write(data)
		if err != nil {
			return err
		}
		if n != len(data) {
			return io.ErrShortWrite
		}
		offset += uint64(n)
		if len(data) < chunk {
			// A short read: the queued reads skip bytes. Ask again from here,
			// for no more than the server gives, or every read would be short.
			queue, next, chunk = nil, offset, min(chunk, max(len(data), 4096))
		}
	}
}

// Upload writes a sibling file and moves it over name once complete, so a
// failed upload leaves the existing file untouched. An existing file's
// permissions carry over, and a new file gets mode unless it is 0. A lost
// connection can still leave the ".part" file behind.
func (c *sftpClient) Upload(name string, src io.Reader, mode uint32) error {
	// shortcut: a fixed temp name, so two simultaneous uploads of one file collide.
	tmp := name + ".kaliumterm.part"
	replacing := false
	if old, err := c.Stat(name); err == nil && !old.IsDir {
		mode, replacing = old.Mode&0o7777, true
	}
	if err := c.write(tmp, src); err != nil {
		if c.Remove(tmp, false) != nil && c.broken() {
			err = fmt.Errorf(i18n.T("%w (an incomplete %s may remain)"), err, tmp)
		}
		return err
	}
	if mode != 0 {
		// A server that cannot set permissions still takes new files.
		if err := c.SetMode(tmp, mode); err != nil && replacing {
			_ = c.Remove(tmp, false)
			return err
		}
	}
	if c.posixRename && c.rename(sftpExtended, sftpString(nil, posixRename), tmp, name) == nil {
		return nil
	}
	err := c.Rename(tmp, name)
	if err == nil {
		return nil
	}
	if !replacing {
		_ = c.Remove(tmp, false)
		return err
	}
	// Plain SFTP rename refuses an existing target: set the old file aside.
	// A backup left by a lost connection is in the way, and not needed while
	// the file itself exists.
	backup := tmp + ".old"
	_ = c.Remove(backup, false)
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

// SetMode sets the permission bits of a file.
func (c *sftpClient) SetMode(name string, mode uint32) error {
	payload, err := sftpPath(name)
	if err != nil {
		return err
	}
	payload = binary.BigEndian.AppendUint32(payload, 4) // Attributes: permissions only.
	_, err = c.request(sftpSetStat, binary.BigEndian.AppendUint32(payload, mode), sftpStatus)
	return err
}

// write fills the file from src, with a window of writes in flight.
func (c *sftpClient) write(name string, src io.Reader) (err error) {
	handle, err := c.openFile(name, sftpWritable|sftpCreate|sftpTruncate)
	if err != nil {
		return err
	}
	var queue []<-chan sftpReply
	// finish waits for the oldest write's status.
	finish := func() error {
		_, err := parseSFTPReply(<-queue[0], sftpStatus)
		queue = queue[1:]
		return err
	}
	defer func() {
		for len(queue) > 0 { // answers still due; the first error stands
			err = errors.Join(err, finish())
		}
		err = errors.Join(err, c.closeHandle(handle))
	}()
	buf := make([]byte, sftpChunkSize)
	var offset uint64
	for {
		n, readErr := io.ReadFull(src, buf)
		if n > 0 {
			payload := binary.BigEndian.AppendUint64(sftpString(nil, handle), offset)
			payload = binary.BigEndian.AppendUint32(payload, uint32(n))
			ch, err := c.send(sftpWrite, append(payload, buf[:n]...))
			if err != nil {
				return err
			}
			queue = append(queue, ch)
			offset += uint64(n)
			for len(queue) >= c.window {
				if err := finish(); err != nil {
					return err
				}
			}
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
	return c.rename(sftpRename, nil, oldName, newName)
}

// posixRename is OpenSSH's extension of SFTP that renames over a file.
const posixRename = "posix-rename@openssh.com"

func (c *sftpClient) rename(kind byte, payload []byte, oldName, newName string) error {
	oldPath, err := sftpPath(oldName)
	if err != nil {
		return err
	}
	newPath, err := sftpPath(newName)
	if err != nil {
		return err
	}
	_, err = c.request(kind, slices.Concat(payload, oldPath, newPath), sftpStatus)
	return err
}

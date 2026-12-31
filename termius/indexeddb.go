package termius

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"math"
	"math/bits"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"unicode/utf16"

	"kaliumterm/i18n"
)

var errTermiusDatabase = errors.New("invalid IndexedDB database structure")

// errTermiusTableUnfinished is a table without its footer, which a
// compaction of the running app is still writing; its records are elsewhere.
var errTermiusTableUnfinished = errors.New("unfinished IndexedDB table")
var termiusLevelCRC = crc32.MakeTable(crc32.Castagnoli)

func termiusMaskedCRC(first, second []byte) uint32 {
	crc := crc32.Update(0, termiusLevelCRC, first)
	crc = crc32.Update(crc, termiusLevelCRC, second)
	return bits.RotateLeft32(crc, 17) + 0xa282ead8
}

type termiusBinary struct {
	raw    []byte
	offset int
	err    error
}

func (b *termiusBinary) take(n uint64) []byte {
	if b.err != nil {
		return nil
	}
	if n > uint64(len(b.raw)-b.offset) {
		b.err = errTermiusDatabase
		return nil
	}
	data := b.raw[b.offset : b.offset+int(n)]
	b.offset += int(n)
	return data
}

func (b *termiusBinary) byte() byte {
	if part := b.take(1); part != nil {
		return part[0]
	}
	return 0
}

func (b *termiusBinary) number() uint64 {
	if b.err != nil {
		return 0
	}
	number, width := binary.Uvarint(b.raw[b.offset:])
	if width <= 0 {
		b.err = errTermiusDatabase
		return 0
	}
	b.offset += width
	return number
}

func (b *termiusBinary) part() []byte {
	return b.take(b.number())
}

func termiusLittleEndian(raw []byte) uint64 {
	var value uint64
	for i := len(raw) - 1; i >= 0; i-- {
		value = (value << 8) | uint64(raw[i])
	}
	return value
}

type termiusLevelValue struct {
	sequence uint64
	data     []byte
}

type termiusLevelRecords map[string]termiusLevelValue

func (entries termiusLevelRecords) set(key []byte, sequence uint64, value []byte) {
	existing, found := entries[string(key)]
	if !found || existing.sequence <= sequence {
		entries[string(key)] = termiusLevelValue{sequence: sequence, data: slices.Clone(value)}
	}
}

func termiusLevelLog(raw []byte, entries termiusLevelRecords) error {
	const blockSize = 32 * 1024
	var pending []byte
	for len(raw) != 0 {
		block := raw[:min(blockSize, len(raw))]
		raw = raw[len(block):]
		for len(block) >= 7 {
			checksum := binary.LittleEndian.Uint32(block[:4])
			length := int(binary.LittleEndian.Uint16(block[4:6]))
			kindByte := block[6:7]
			kind := kindByte[0]
			block = block[7:]
			if length > len(block) || kind == 0 {
				break // A short final fragment can be observed while the source app is running.
			}
			fragment := block[:length]
			block = block[length:]
			if checksum != termiusMaskedCRC(kindByte, fragment) {
				// A record torn by the running app: like LevelDB, keep what came before.
				return nil
			}
			switch kind {
			case 1:
				if err := termiusLevelBatch(fragment, entries); err != nil {
					return err
				}
				pending = nil
			case 2:
				pending = slices.Clone(fragment)
			case 3, 4:
				if pending == nil {
					continue
				}
				pending = append(pending, fragment...)
				if kind == 4 {
					if err := termiusLevelBatch(pending, entries); err != nil {
						return err
					}
					pending = nil
				}
			default:
				return errTermiusDatabase
			}
		}
	}
	return nil
}

func termiusLevelBatch(raw []byte, entries termiusLevelRecords) error {
	reader := termiusBinary{raw: raw}
	sequence := termiusLittleEndian(reader.take(8))
	count := termiusLittleEndian(reader.take(4))
	if count > uint64(len(raw)) || sequence+count < sequence {
		return errTermiusDatabase
	}
	for i := uint64(0); i < count; i++ {
		kind := reader.byte()
		key := reader.part()
		var value []byte
		if kind == 1 {
			value = reader.part()
		} else if kind != 0 {
			return errTermiusDatabase
		}
		if reader.err != nil {
			return reader.err
		}
		entries.set(key, sequence+i, value)
	}
	return reader.err
}

func termiusSnappy(raw []byte) ([]byte, error) {
	reader := termiusBinary{raw: raw}
	size := reader.number()
	if size > maxTermiusImportFile {
		return nil, errTermiusDatabase
	}
	result := make([]byte, 0, int(size))
	for reader.offset < len(raw) && reader.err == nil {
		tag := uint64(reader.byte())
		var length uint64
		var distance uint64
		switch tag & 3 {
		case 0:
			length = tag >> 2
			if length >= 60 {
				length = termiusLittleEndian(reader.take(length - 59))
			}
			length++
			if length > size-uint64(len(result)) {
				return nil, errTermiusDatabase
			}
			result = append(result, reader.take(length)...)
			continue
		case 1:
			length = 4 + ((tag >> 2) & 7)
			distance = ((tag & 0xe0) << 3) | uint64(reader.byte())
		case 2:
			length = 1 + (tag >> 2)
			distance = termiusLittleEndian(reader.take(2))
		case 3:
			length = 1 + (tag >> 2)
			distance = termiusLittleEndian(reader.take(4))
		}
		if distance == 0 || distance > uint64(len(result)) || length > size-uint64(len(result)) {
			return nil, errTermiusDatabase
		}
		for i := uint64(0); i < length; i++ {
			result = append(result, result[len(result)-int(distance)])
		}
	}
	if reader.err != nil || uint64(len(result)) != size {
		return nil, errTermiusDatabase
	}
	return result, nil
}

func termiusLevelBlock(file []byte, handle *termiusBinary) ([]byte, error) {
	offset, size := handle.number(), handle.number()
	if handle.err != nil || offset > uint64(len(file)) || uint64(len(file))-offset < 5 ||
		size > uint64(len(file))-offset-5 {
		return nil, errTermiusDatabase
	}
	raw := file[offset : offset+size]
	trailer := file[offset+size : offset+size+5]
	if binary.LittleEndian.Uint32(trailer[1:]) != termiusMaskedCRC(raw, trailer[:1]) {
		return nil, errTermiusDatabase
	}
	switch trailer[0] {
	case 0:
		return raw, nil
	case 1:
		return termiusSnappy(raw)
	default:
		return nil, errTermiusDatabase
	}
}

func termiusBlockRecords(raw []byte, use func(key, value []byte) error) error {
	if len(raw) < 4 {
		return errTermiusDatabase
	}
	count := uint64(binary.LittleEndian.Uint32(raw[len(raw)-4:]))
	if count > uint64(len(raw)-4)/4 {
		return errTermiusDatabase
	}
	reader := termiusBinary{raw: raw[:len(raw)-4-int(count)*4]}
	var key []byte
	for reader.offset < len(reader.raw) {
		shared, unshared, length := reader.number(), reader.number(), reader.number()
		if shared > uint64(len(key)) {
			return errTermiusDatabase
		}
		key = append(key[:shared], reader.take(unshared)...)
		value := reader.take(length)
		if reader.err != nil {
			return reader.err
		}
		if err := use(key, value); err != nil {
			return err
		}
	}
	return nil
}

func termiusLevelTable(file []byte, entries termiusLevelRecords) error {
	const magic = 0xdb4775248b80fb57
	if len(file) < 48 || binary.LittleEndian.Uint64(file[len(file)-8:]) != magic {
		return errTermiusTableUnfinished
	}
	footer := termiusBinary{raw: file[len(file)-48 : len(file)-8]}
	footer.number() // Meta-index offset.
	footer.number() // Meta-index size.
	index, err := termiusLevelBlock(file[:len(file)-48], &footer)
	if err != nil {
		return err
	}
	return termiusBlockRecords(index, func(_, handle []byte) error {
		pointer := termiusBinary{raw: handle}
		data, err := termiusLevelBlock(file[:len(file)-48], &pointer)
		if err != nil {
			return err
		}
		return termiusBlockRecords(data, func(key, value []byte) error {
			if len(key) < 8 {
				return errTermiusDatabase
			}
			end := len(key) - 8
			tag := binary.LittleEndian.Uint64(key[end:])
			if tag&255 == 0 {
				value = nil
			} else if tag&255 != 1 {
				return errTermiusDatabase
			}
			entries.set(key[:end], tag>>8, value)
			return nil
		})
	})
}

func termiusReadIndexedDB(dir string) (termiusRecords, error) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.New("could not list Termius IndexedDB files")
	}
	entries := make(termiusLevelRecords)
	var total int
	for _, file := range files {
		name := file.Name()
		extension := filepath.Ext(name)
		if extension != ".ldb" && extension != ".sst" && extension != ".log" {
			continue
		}
		// Chromium's LevelDB stores use numbered files; ignore unrelated logs.
		if _, err := strconv.ParseUint(name[:len(name)-len(extension)], 10, 64); err != nil {
			continue
		}
		if kind, err := file.Info(); err != nil || !kind.Mode().IsRegular() {
			continue
		}
		read, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			return nil, errors.New("could not open a Termius IndexedDB file")
		}
		raw, err := io.ReadAll(io.LimitReader(read, maxTermiusImportFile+1))
		read.Close()
		if err != nil || len(raw) > maxTermiusImportFile || total+len(raw) > 4*maxTermiusImportFile {
			return nil, errors.New(i18n.T("Termius IndexedDB files are unavailable or too large"))
		}
		total += len(raw)
		if extension == ".log" {
			err = termiusLevelLog(raw, entries)
		} else {
			err = termiusLevelTable(raw, entries)
		}
		clear(raw)
		if err != nil && !errors.Is(err, errTermiusTableUnfinished) {
			return nil, err
		}
	}
	return termiusIndexedRecords(entries), nil
}

func termiusIndexedPrefix(raw []byte) (ids [3]uint64, rest []byte, valid bool) {
	reader := termiusBinary{raw: raw}
	first := reader.byte()
	for i, size := range []byte{first>>5 + 1, ((first >> 2) & 7) + 1, (first & 3) + 1} {
		ids[i] = termiusLittleEndian(reader.take(uint64(size)))
	}
	return ids, raw[reader.offset:], reader.err == nil
}

func termiusUTF16(raw []byte, order binary.ByteOrder) string {
	units := make([]uint16, len(raw)/2)
	for i := range units {
		units[i] = order.Uint16(raw[i*2:])
	}
	return string(utf16.Decode(units))
}

func termiusIndexedRecords(entries termiusLevelRecords) termiusRecords {
	names := make(map[uint64]string)
	for key, value := range entries {
		prefix, rest, valid := termiusIndexedPrefix([]byte(key))
		if !valid || prefix != [3]uint64{} || len(rest) == 0 || rest[0] != 201 || value.data == nil || len(value.data) > 8 {
			continue
		}
		reader := termiusBinary{raw: rest[1:]}
		first := reader.number()
		if first > uint64(len(rest))/2 {
			continue
		}
		reader.take(first * 2) // Origin.
		length := reader.number()
		if length > uint64(len(rest))/2 {
			continue
		}
		name := termiusUTF16(reader.take(length*2), binary.BigEndian)
		if reader.err == nil {
			names[termiusLittleEndian(value.data)] = name
		}
	}
	records := make(termiusRecords)
	for key, value := range entries {
		prefix, _, valid := termiusIndexedPrefix([]byte(key))
		if !valid || value.data == nil || prefix[0] == 0 || prefix[1] == 0 || prefix[2] != 1 {
			continue
		}
		switch kind := names[prefix[0]]; kind {
		case "hosts", "groups", "tags", "tag_hosts", "ssh_configs", "telnet_configs", "keys", "ssh_identities",
			"ssh_config_identities", "snippets", "snippets_packages", "pf_rules", "known_hosts":
			if record, err := termiusIndexedValue(value.data); err == nil {
				records[kind] = append(records[kind], record)
			}
		}
	}
	return records
}

func termiusIndexedValue(raw []byte) (termiusRecord, error) {
	reader := termiusBinary{raw: raw}
	reader.number() // Chromium record version.
	body := raw[reader.offset:]
	if bytes.HasPrefix(body, []byte{0xff, 0x11, 2}) {
		var err error
		body, err = termiusSnappy(body[3:])
		if err != nil {
			return nil, err
		}
	}
	for i := 0; i+2 < len(body); i++ {
		if body[i] == 0xff && body[i+2] == 'o' {
			object := termiusV8{termiusBinary: termiusBinary{raw: body, offset: i + 2}}
			if value, ok := object.value(0).(map[string]any); ok && object.err == nil {
				return termiusRecord(value), nil
			}
			break
		}
	}
	return nil, errTermiusDatabase
}

type termiusV8 struct {
	termiusBinary
	objects []any
}

func (r *termiusV8) tag() byte {
	for r.err == nil {
		switch tag := r.byte(); tag {
		case 0:
		case '?':
			r.number()
		default:
			return tag
		}
	}
	return 0
}

func (r *termiusV8) properties(end byte, depth int) map[string]any {
	fields := make(map[string]any)
	for r.err == nil {
		position := r.offset
		if r.tag() == end {
			break
		}
		r.offset = position
		key := r.value(depth)
		label, ok := key.(string)
		if !ok {
			if number, numeric := key.(int64); numeric {
				label = strconv.FormatInt(number, 10)
			} else {
				r.err = errTermiusDatabase
				break
			}
		}
		fields[label] = r.value(depth)
	}
	return fields
}

func (r *termiusV8) value(depth int) any {
	if depth > 32 {
		r.err = errTermiusDatabase
		return nil
	}
	switch tag := r.tag(); tag {
	case '_', '0', '-':
		return nil
	case 'T', 'y':
		return true
	case 'F', 'x':
		return false
	case 'I':
		n := r.number()
		return int64(n>>1) ^ -int64(n&1)
	case 'U':
		return int64(r.number())
	case 'N', 'D', 'n':
		return math.Float64frombits(termiusLittleEndian(r.take(8)))
	case 'S':
		return string(r.part())
	case '"':
		bytes := r.part()
		latin1 := make([]rune, len(bytes))
		for i, b := range bytes {
			latin1[i] = rune(b)
		}
		return string(latin1)
	case 'c':
		return termiusUTF16(r.part(), binary.LittleEndian)
	case '^':
		id := r.number()
		if id < uint64(len(r.objects)) {
			return r.objects[id]
		}
	case 'o', 'a', 'A':
		id := len(r.objects)
		r.objects = append(r.objects, nil)
		var value any
		switch tag {
		case 'o':
			value = r.properties('{', depth+1)
			r.number()
		case 'A':
			length := r.number()
			if length > uint64(len(r.raw)-r.offset) {
				r.err = errTermiusDatabase
				return nil
			}
			array := make([]any, 0, int(length))
			for i := uint64(0); i < length && r.err == nil; i++ {
				array = append(array, r.value(depth+1))
			}
			value = array
			r.properties('$', depth+1)
			r.number()
			r.number()
		case 'a':
			r.number()
			value = r.properties('@', depth+1)
			r.number()
			r.number()
		}
		r.objects[id] = value
		return value
	}
	r.err = fmt.Errorf("%w: unsupported stored value", errTermiusDatabase)
	return nil
}

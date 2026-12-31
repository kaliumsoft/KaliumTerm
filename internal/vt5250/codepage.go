package vt5250

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	kalium5250 "github.com/kaliumsoft/Kalium5250"
)

var codeTables sync.Map // CCSID to *[256]rune

// CodeTable is the characters of a single-byte CCSID's bytes 0x40 to 0xFF, 0
// elsewhere. Kalium5250 does not export its tables, so a session with a host
// in memory is asked to show them.
func CodeTable(ccsid int) (*[256]rune, error) {
	if table, ok := codeTables.Load(ccsid); ok {
		return table.(*[256]rune), nil
	}
	client, host := net.Pipe()
	defer host.Close()
	// Clear, write to display, address row 1 column 1.
	data := []byte{0x04, 0x40, 0x04, 0x11, 0x00, 0x08, 0x11, 1, 1}
	for b := 0x40; b <= 0xff; b++ {
		data = append(data, byte(b))
	}
	record := append([]byte{0, byte(10 + len(data)), 0x12, 0xa0, 0, 0, 4, 0, 0, 3}, data...)
	record = append(record, 255, 255, 239) // the last byte 0xFF doubled, end of record
	go func() {
		go func() { _, _ = io.Copy(io.Discard, host) }()
		_, _ = host.Write(append([]byte{255, 251, 0, 255, 251, 25}, record...))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := kalium5250.Dial(ctx, kalium5250.Config{Conn: client, CCSID: ccsid})
	if err != nil {
		return nil, err
	}
	defer s.Close()
	var table [256]rune
	for i, c := range s.Snapshot().Cells[:0xc0] {
		table[0x40+i] = c.Rune
	}
	codeTables.Store(ccsid, &table)
	return &table, nil
}

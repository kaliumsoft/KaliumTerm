package builtin

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
)

func socksReply(w io.Writer, code byte) error {
	_, err := w.Write([]byte{5, code, 0, 1, 0, 0, 0, 0, 0, 0})
	return err
}

// Read exactly the handshake so a pipelined payload stays in the socket.
func socksDestination(c io.ReadWriter) (string, error) {
	var buf [255]byte
	read := func(n int) error { _, err := io.ReadFull(c, buf[:n]); return err }
	invalid := errors.New("invalid SOCKS5 request")
	if read(2) != nil || buf[0] != 5 {
		return "", invalid
	}
	n := int(buf[1])
	if read(n) != nil || bytes.IndexByte(buf[:n], 0) < 0 {
		c.Write([]byte{5, 255})
		return "", invalid
	}
	if _, err := c.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	if read(4) != nil || buf[0] != 5 || buf[2] != 0 {
		return "", invalid
	}
	if buf[1] != 1 {
		socksReply(c, 7)
		return "", invalid
	}
	var host string
	switch buf[3] {
	case 1, 4:
		n = net.IPv4len
		if buf[3] == 4 {
			n = net.IPv6len
		}
		if err := read(n); err != nil {
			return "", err
		}
		host = net.IP(buf[:n]).String()
	case 3:
		if read(1) != nil || buf[0] == 0 {
			return "", invalid
		}
		n = int(buf[0])
		if read(n) != nil || bytes.ContainsAny(buf[:n], "[]:\x00") {
			return "", invalid
		}
		host = string(buf[:n])
	default:
		socksReply(c, 8)
		return "", invalid
	}
	if err := read(2); err != nil {
		return "", err
	}
	port := binary.BigEndian.Uint16(buf[:2])
	if port == 0 {
		socksReply(c, 1)
		return "", invalid
	}
	return net.JoinHostPort(host, strconv.Itoa(int(port))), nil
}

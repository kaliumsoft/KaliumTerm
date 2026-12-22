package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"time"
)

const (
	telnetIAC  = 255
	telnetDont = 254
	telnetDo   = 253
	telnetWont = 252
	telnetWill = 251
	telnetSB   = 250
	telnetSE   = 240

	telnetEcho         = 1
	telnetTerminalType = 24
	telnetWindowSize   = 31
)

type telnetState uint8

const (
	telnetData telnetState = iota
	telnetCommand
	telnetOption
	telnetSub
	telnetSubCommand
)

type telnetProtocol struct {
	state      telnetState
	optionVerb byte
	sub        [512]byte
	subLength  int
	ours       [256]bool
	theirs     [256]bool
	termType   string
	rows, cols uint16
}

func (t *telnetProtocol) receive(input []byte) (output, reply []byte) {
	for _, b := range input {
		switch t.state {
		case telnetData:
			if b == telnetIAC {
				t.state = telnetCommand
			} else {
				output = append(output, b)
			}
		case telnetCommand:
			t.state = telnetData
			switch b {
			case telnetIAC:
				output = append(output, b)
			case telnetWill, telnetWont, telnetDo, telnetDont:
				t.optionVerb = b
				t.state = telnetOption
			case telnetSB:
				t.subLength = 0
				t.state = telnetSub
			}
		case telnetOption:
			reply = t.negotiate(reply, t.optionVerb, b)
			t.state = telnetData
		case telnetSub:
			if b == telnetIAC {
				t.state = telnetSubCommand
			} else {
				t.appendSub(b)
			}
		case telnetSubCommand:
			if b == telnetSE {
				if t.subLength >= 2 && t.sub[0] == telnetTerminalType && t.sub[1] == 1 {
					reply = append(reply, telnetIAC, telnetSB, telnetTerminalType, 0)
					reply = appendTelnetEscaped(reply, []byte(t.termType))
					reply = append(reply, telnetIAC, telnetSE)
				}
				t.state = telnetData
			} else {
				t.appendSub(b)
				t.state = telnetSub
			}
		}
	}
	return output, reply
}

func (t *telnetProtocol) appendSub(b byte) {
	if t.subLength < len(t.sub) {
		t.sub[t.subLength] = b
		t.subLength++
	}
}

func (t *telnetProtocol) negotiate(reply []byte, command, option byte) []byte {
	switch command {
	case telnetWill:
		if option != telnetEcho && option != telnetWindowSize {
			return append(reply, telnetIAC, telnetDont, option)
		}
		if !t.theirs[option] {
			t.theirs[option] = true
			return append(reply, telnetIAC, telnetDo, option)
		}
	case telnetWont:
		if t.theirs[option] {
			t.theirs[option] = false
			return append(reply, telnetIAC, telnetDont, option)
		}
	case telnetDo:
		if option != telnetEcho && option != telnetTerminalType && option != telnetWindowSize {
			return append(reply, telnetIAC, telnetWont, option)
		}
		if !t.ours[option] {
			t.ours[option] = true
			reply = append(reply, telnetIAC, telnetWill, option)
			if option == telnetWindowSize {
				reply = t.windowSize(reply)
			}
		}
	case telnetDont:
		if t.ours[option] {
			t.ours[option] = false
			return append(reply, telnetIAC, telnetWont, option)
		}
	}
	return reply
}

func (t *telnetProtocol) windowSize(reply []byte) []byte {
	reply = append(reply, telnetIAC, telnetSB, telnetWindowSize)
	reply = appendTelnetEscaped(reply, []byte{byte(t.cols >> 8), byte(t.cols), byte(t.rows >> 8), byte(t.rows)})
	return append(reply, telnetIAC, telnetSE)
}

func appendTelnetEscaped(dst, input []byte) []byte {
	for _, b := range input {
		dst = append(dst, b)
		if b == telnetIAC {
			dst = append(dst, b)
		}
	}
	return dst
}

// telnetLines sends each line end of input as CRLF. afterCR is whether the
// input before this ended in CR, so a CRLF split between writes stays one.
func telnetLines(input []byte, afterCR *bool) []byte {
	output := make([]byte, 0, len(input))
	for _, b := range input {
		switch {
		case b == '\n' && *afterCR:
		case b == '\r' || b == '\n':
			output = append(output, '\r', '\n')
		default:
			output = append(output, b)
		}
		*afterCR = b == '\r'
	}
	return output
}

type telnetOptions struct {
	TerminalType string
	Rows, Cols   uint16
	Password     string
}

const telnetTimeout = 20 * time.Second

type telnetConnection struct {
	conn   net.Conn
	output io.Writer
	stop   func() bool
	mu     sync.Mutex
	proto  telnetProtocol
	secret string
	// login holds the first output, so a prompt split across reads is found.
	login []byte
	// afterCR is whether the last input written ended in CR.
	afterCR bool
}

func openTelnetWithOptions(ctx context.Context, address string, output io.Writer, options telnetOptions) (io.WriteCloser, func() error, error) {
	dialer := net.Dialer{Timeout: telnetTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, nil, err
	}
	if options.TerminalType == "" {
		options.TerminalType = "xterm"
	}
	if options.Rows == 0 {
		options.Rows = 24
	}
	if options.Cols == 0 {
		options.Cols = 80
	}
	client := &telnetConnection{
		conn: conn, output: output, secret: options.Password,
		proto: telnetProtocol{
			termType: strings.ToUpper(options.TerminalType),
			rows:     options.Rows, cols: options.Cols,
		},
	}
	client.stop = context.AfterFunc(ctx, func() { _ = conn.Close() })
	return client, client.read, nil
}

func (t *telnetConnection) Close() error {
	t.stop()
	err := t.conn.Close()
	if errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

func (t *telnetConnection) writeWire(data []byte) error {
	if len(data) == 0 {
		return nil
	}
	if err := t.conn.SetWriteDeadline(time.Now().Add(telnetTimeout)); err != nil {
		return err
	}
	_, err := t.conn.Write(data)
	return err
}

func (t *telnetConnection) Write(input []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	lines := telnetLines(input, &t.afterCR)
	if err := t.writeWire(appendTelnetEscaped(nil, lines)); err != nil {
		return 0, err
	}
	if !t.proto.theirs[telnetEcho] && len(lines) > 0 {
		if _, err := t.output.Write(lines); err != nil {
			return len(input), err
		}
	}
	return len(input), nil
}

func (t *telnetConnection) Resize(rows, cols uint16) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.proto.rows, t.proto.cols = rows, cols
	if t.proto.ours[telnetWindowSize] {
		return t.writeWire(t.proto.windowSize(nil))
	}
	return nil
}

func (t *telnetConnection) read() error {
	defer t.Close()
	var buffer [8192]byte
	for {
		n, err := t.conn.Read(buffer[:])
		if n > 0 {
			if receiveErr := t.receive(buffer[:n]); receiveErr != nil {
				return receiveErr
			}
		}
		if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
			return nil
		}
		if err != nil {
			return err
		}
	}
}

func (t *telnetConnection) receive(input []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	output, reply := t.proto.receive(input)
	if len(output) != 0 {
		// The existing client only checks the first display message.
		if t.secret != "" {
			t.login = append(t.login, output...)
			// At the end only: a banner that mentions a password comes before the user name.
			prompt := bytes.HasSuffix(bytes.ToLower(bytes.TrimRight(t.login, " \t")), []byte("password:"))
			if prompt {
				reply = appendTelnetEscaped(reply, telnetLines([]byte(t.secret+"\n"), new(bool)))
			}
			if len(t.login) >= 1024 || prompt {
				t.secret, t.login = "", nil // answer once, or give up on a long banner
			}
		}
		if _, err := t.output.Write(output); err != nil {
			return err
		}
	}
	return t.writeWire(reply)
}

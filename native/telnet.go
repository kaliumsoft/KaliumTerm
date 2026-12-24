package native

import (
	"context"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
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
	// Username and Password are the saved login; the prompts are extra ones to
	// answer with them, separated by commas.
	Username, UserPrompts, PasswordPrompts string
	TerminalType                           string
	Rows, Cols                             uint16
	Password                               string
}

const telnetTimeout = 20 * time.Second

type telnetConnection struct {
	conn   net.Conn
	output io.Writer
	stop   func() bool
	mu     sync.Mutex
	proto  telnetProtocol
	user   string
	secret string
	// userPrompts and passwordPrompts are what the server asks with, in lower case.
	userPrompts, passwordPrompts []string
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
		conn: conn, output: output, user: options.Username, secret: options.Password,
		userPrompts:     telnetPrompts("login, username, user name, user", options.UserPrompts),
		passwordPrompts: telnetPrompts("password", options.PasswordPrompts),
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

// telnetPrompts are the prompts in lists, separated by commas, in lower case.
// A colon follows one that ends in a letter or digit.
func telnetPrompts(lists ...string) []string {
	var prompts []string
	for _, prompt := range strings.Split(strings.ToLower(strings.Join(lists, ",")), ",") {
		prompt = strings.TrimSpace(prompt)
		if prompt == "" {
			continue
		}
		if last, _ := utf8.DecodeLastRuneInString(prompt); unicode.IsLetter(last) || unicode.IsDigit(last) {
			prompt += ":"
		}
		prompts = append(prompts, prompt)
	}
	return prompts
}

// answer returns the saved user name or password if output ends in its
// prompt. Each is sent once, so a refused login is not tried again.
func (t *telnetConnection) answer(output []byte) string {
	if t.user == "" && t.secret == "" {
		return ""
	}
	t.login = append(t.login, output...)
	// At the end only: a banner can mention a password before the user name is asked.
	shown := strings.ToLower(strings.TrimRight(string(t.login), " \t"))
	asks := func(prompts []string) bool {
		return slices.ContainsFunc(prompts, func(prompt string) bool { return strings.HasSuffix(shown, prompt) })
	}
	switch {
	case t.secret != "" && asks(t.passwordPrompts):
		secret := t.secret
		t.user, t.secret, t.login = "", "", nil
		return secret
	case t.user != "" && asks(t.userPrompts):
		user := t.user
		t.user, t.login = "", nil
		return user
	case len(t.login) >= 1024:
		t.user, t.secret, t.login = "", "", nil // give up on a long banner
	}
	return ""
}

func (t *telnetConnection) receive(input []byte) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	output, reply := t.proto.receive(input)
	if len(output) != 0 {
		if answer := t.answer(output); answer != "" {
			reply = appendTelnetEscaped(reply, telnetLines([]byte(answer+"\n"), new(bool)))
		}
		if _, err := t.output.Write(output); err != nil {
			return err
		}
	}
	return t.writeWire(reply)
}

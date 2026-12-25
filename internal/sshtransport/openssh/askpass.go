package openssh

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

type Request struct{ Token, Prompt, Hop string }
type askpassReply struct {
	Secret string
	OK     bool
}

// ServeAskpass answers the prompts of one ssh, until ctx ends. ssh starts
// this program to ask, which connects back with the token in its environment.
func ServeAskpass(ctx context.Context, answer func(Request) (string, bool)) (env []string, err error) {
	executable, err := os.Executable()
	if err != nil {
		return nil, err
	}
	var key [16]byte
	if _, err := rand.Read(key[:]); err != nil {
		return nil, err
	}
	token := hex.EncodeToString(key[:])
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	context.AfterFunc(ctx, func() { _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				_ = conn.SetReadDeadline(time.Now().Add(10 * time.Second))
				var request Request
				if json.NewDecoder(io.LimitReader(conn, 64<<10)).Decode(&request) != nil ||
					subtle.ConstantTimeCompare([]byte(request.Token), []byte(token)) != 1 {
					return
				}
				request.Prompt = strings.TrimSpace(request.Prompt)
				secret, ok := answer(request)
				_ = json.NewEncoder(conn).Encode(askpassReply{secret, ok})
			}()
		}
	}()
	return []string{"SSH_ASKPASS=" + executable, "SSH_ASKPASS_REQUIRE=force", "DISPLAY=kaliumterm-local",
		"KALIUMTERM_ASKPASS_ADDRESS=" + listener.Addr().String(), "KALIUMTERM_ASKPASS_TOKEN=" + token}, nil
}

// AskApp asks the KaliumTerm at address for the answer to ssh's prompt.
func AskApp(address, prompt string) (string, bool) {
	conn, err := net.DialTimeout("tcp", address, 10*time.Second)
	if err != nil {
		return "", false
	}
	defer conn.Close()
	var reply askpassReply
	if json.NewEncoder(conn).Encode(Request{os.Getenv("KALIUMTERM_ASKPASS_TOKEN"), prompt, os.Getenv("KALIUMTERM_ASKPASS_HOP")}) != nil ||
		json.NewDecoder(conn).Decode(&reply) != nil {
		return "", false
	}
	return reply.Secret, reply.OK
}

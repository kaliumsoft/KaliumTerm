package native

import (
	"context"
	"errors"
	"golang.org/x/crypto/ssh"
	tr "kyroterm/internal/sshtransport"
	"kyroterm/internal/sshtransport/builtin"
	"net"
	"slices"
	"testing"
)

func TestBuiltinAuthentication(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	for _, password := range []string{"wrong", "right"} {
		server := startSSHServer(t, "127.0.0.1", "password")
		verified := false
		b := builtin.Backend{Verify: func(_ context.Context, _ tr.Options, _ net.Addr, k ssh.PublicKey) error {
			verified = string(ssh.MarshalAuthorizedKey(k)) == server.key+"\n"
			if !verified {
				return errors.New("wrong key")
			}
			return nil
		}, Secret: func(context.Context, tr.Options, bool) (string, error) {
			if !verified {
				t.Fatal("secret before verification")
			}
			return password, nil
		}}
		o := tr.Options{Host: server.host, Port: server.port, User: "al"}
		client, err := b.Dial(t.Context(), o)
		if client != nil {
			client.Close()
		}
		if (err == nil) != (password == "right") || tr.Retryable(err) {
			t.Fatal(err)
		}
		events, _ := server.log()
		if !slices.Equal(events[:min(1, len(events))], []string{"password al " + password}) || len(events) > 2 {
			t.Fatal(events)
		}
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if _, err = b.Dial(ctx, o); !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	}
}

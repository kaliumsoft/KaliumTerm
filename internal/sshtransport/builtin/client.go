// Package builtin opens SSH connections without starting external programs.
package builtin

import (
	"context"
	"errors"
	"fmt"
	"golang.org/x/crypto/ssh/agent"
	"io"
	"net"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	tr "kaliumterm/internal/sshtransport"

	"kaliumterm/i18n"
)

type Backend struct {
	Challenge func(ctx context.Context, o tr.Options, message, question string, echo bool) (string, error)
	Verify    func(context.Context, tr.Options, net.Addr, ssh.PublicKey) error
	Secret    func(context.Context, tr.Options, bool) (string, error)
	State     func(string)
	// KnownKeys are the types of the host keys known for a hop.
	KnownKeys func(tr.Options) []string
}

type ownedConn struct {
	net.Conn
	closeOnce func() error
}

func (c ownedConn) Close() error { return c.closeOnce() }

// The SSH reader and the caller can both close a tunnel during shutdown.
func ownTunnel(channel net.Conn, parent *ssh.Client) net.Conn {
	return ownedConn{channel, sync.OnceValue(func() error {
		err := parent.Close()
		if errors.Is(err, net.ErrClosed) {
			return nil
		}
		return err
	})}
}

func (b Backend) state(s string) {
	if b.State != nil {
		b.State(s)
	}
}

// preferKnown moves the algorithms for the known key types to the front, as
// ssh does: another of the server's keys would look like a changed one.
func preferKnown(algorithms, types []string) []string {
	rank := func(algorithm string) int {
		if algorithm == ssh.KeyAlgoRSASHA256 || algorithm == ssh.KeyAlgoRSASHA512 {
			algorithm = ssh.KeyAlgoRSA // the type of the key they sign with
		}
		if slices.Contains(types, algorithm) {
			return 0
		}
		return 1
	}
	slices.SortStableFunc(algorithms, func(a, b string) int { return rank(a) - rank(b) })
	return algorithms
}

func (b Backend) Dial(ctx context.Context, o tr.Options) (*ssh.Client, error) {
	route := append(o.Jumps[:len(o.Jumps):len(o.Jumps)], o)
	for _, hop := range route {
		if hop.User == "" || hop.Host == "" || b.Verify == nil {
			return nil, tr.Failure(tr.Unsupported, errors.New("provide a host and username for every hop or select System OpenSSH"))
		}
	}
	var via *ssh.Client
	for _, hop := range route {
		if hop.Port == 0 {
			hop.Port = 22
		}
		if hop.Timeout <= 0 {
			hop.Timeout = 10 * time.Second
		}
		address := net.JoinHostPort(hop.Host, strconv.Itoa(int(hop.Port)))
		b.state(i18n.K("Connecting"))
		var dial = (&net.Dialer{}).DialContext
		if via != nil {
			dial = via.DialContext
		}
		timeout, cancel := context.WithTimeout(ctx, hop.Timeout)
		raw, err := dial(timeout, "tcp", address)
		cancel()
		if err != nil {
			if via != nil {
				via.Close()
			}
			if ctx.Err() != nil {
				return nil, tr.Failure(tr.Canceled, ctx.Err())
			}
			return nil, tr.Failure(tr.Network, err)
		}
		if via != nil {
			raw = ownTunnel(raw, via)
		}
		via, err = b.dial(ctx, hop, raw, address)
		if err != nil {
			return nil, err
		}
	}
	return via, nil
}

func (b Backend) dial(ctx context.Context, o tr.Options, raw net.Conn, address string) (*ssh.Client, error) {
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	// SSH channels do not support SetDeadline. Bound the full handshake on every hop.
	timerHandshake := time.AfterFunc(o.Timeout, func() { raw.Close() })
	defer timerHandshake.Stop()
	deadline := func() { timerHandshake.Reset(o.Timeout) }
	var failure error
	var err error
	var verified, submitted bool
	prompt := func(key bool) (string, error) {
		if !verified || b.Secret == nil {
			return "", errors.New("no credential available")
		}
		timerHandshake.Stop()
		defer deadline()
		secret, err := b.Secret(ctx, o, key)
		if err != nil {
			failure = tr.Failure(tr.Authentication, err)
		}
		return secret, err
	}
	algorithms := ssh.SupportedAlgorithms().HostKeys
	if b.KnownKeys != nil {
		algorithms = preferKnown(algorithms, b.KnownKeys(o))
	}
	cfg := &ssh.ClientConfig{User: o.User, HostKeyAlgorithms: algorithms,
		HostKeyCallback: func(_ string, remote net.Addr, key ssh.PublicKey) error {
			b.state(i18n.K("Verifying host"))
			timerHandshake.Stop()
			defer deadline()
			if err := b.Verify(ctx, o, remote, key); err != nil {
				failure = tr.Failure(tr.HostKey, err)
				return failure
			}
			verified = true
			b.state(i18n.K("Authenticating"))
			return nil
		}}
	var stopAgent func() bool
	var timer *time.Timer
	var socket io.ReadWriteCloser
	defer func() {
		if stopAgent != nil {
			stopAgent()
			timer.Stop()
			socket.Close()
		}
	}()
	if o.Agent {
		cfg.Auth = append(cfg.Auth, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			socket, err = openAgent(ctx, o.Timeout)
			if err != nil {
				failure = tr.Failure(tr.Unsupported, err)
				return nil, failure
			}
			conn := socket
			stopAgent = context.AfterFunc(ctx, func() { conn.Close() })
			timer = time.AfterFunc(o.Timeout, func() { conn.Close() })

			signers, err := agent.NewClient(conn).Signers()
			if err != nil {
				failure = tr.Failure(tr.Authentication, err)
			}
			return signers, err
		}))
	} else if o.KeyPath != "" {
		cfg.Auth = append(cfg.Auth, ssh.PublicKeysCallback(func() ([]ssh.Signer, error) {
			rawKey, err := os.ReadFile(o.KeyPath)
			if err != nil {
				failure = tr.Failure(tr.Unsupported, err)
				return nil, failure
			}
			defer clear(rawKey)
			signer, err := ssh.ParsePrivateKey(rawKey)
			var missing *ssh.PassphraseMissingError
			if errors.As(err, &missing) {
				pass, e := prompt(true)
				if e != nil {
					return nil, e
				}
				signer, err = ssh.ParsePrivateKeyWithPassphrase(rawKey, []byte(pass))
			}
			if err != nil {
				failure = tr.Failure(tr.Authentication, errors.New("check private key format and passphrase or select System OpenSSH"))
				return nil, failure
			}
			submitted = true
			return []ssh.Signer{signer}, nil
		}))
	}
	// x/crypto goes on to the next method after an error, which must not ask
	// again for a password the user canceled.
	var declined error
	cfg.Auth = append(cfg.Auth, ssh.RetryableAuthMethod(ssh.PasswordCallback(func() (string, error) {
		submitted = true
		secret, err := prompt(false)
		if errors.Is(err, context.Canceled) {
			declined = failure
		}
		return secret, err
	}), 3))
	if b.Challenge != nil {
		cfg.Auth = append(cfg.Auth, ssh.RetryableAuthMethod(ssh.KeyboardInteractive(func(name, instruction string, questions []string, echo []bool) ([]string, error) {
			if !verified || len(questions) != len(echo) {
				return nil, errors.New("invalid SSH challenge")
			}
			if declined != nil {
				failure = declined
				return nil, failure
			}
			timerHandshake.Stop()
			defer deadline()
			answers := make([]string, len(questions))
			for i, q := range questions {
				message := fmt.Sprintf("%s@%s · %s\n%s\n%s", o.User, address, name, instruction, q)
				answer, err := b.Challenge(ctx, o, message, q, echo[i])
				if err != nil {
					failure = tr.Failure(tr.Authentication, err)
					return nil, failure
				}
				answers[i] = answer
			}
			return answers, nil
		}), 3))
	}
	conn, chans, requests, err := ssh.NewClientConn(raw, address, cfg)
	if err != nil {
		raw.Close()
		if ctx.Err() != nil {
			return nil, tr.Failure(tr.Canceled, ctx.Err())
		}
		if failure != nil {
			return nil, failure
		}
		if verified || submitted {
			return nil, tr.Failure(tr.Authentication, fmt.Errorf("check credentials for %s or select System OpenSSH", address))
		}
		var ne net.Error
		if errors.As(err, &ne) {
			return nil, tr.Failure(tr.Network, err)
		}
		return nil, tr.Failure(tr.Unsupported, err)
	}
	timerHandshake.Stop()
	return ssh.NewClient(conn, chans, requests), nil
}

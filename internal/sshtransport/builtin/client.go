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
	"strconv"
	"time"

	"golang.org/x/crypto/ssh"
	tr "kyroterm/internal/sshtransport"
)

type Backend struct {
	Challenge func(context.Context, string, bool) (string, bool)
	Verify    func(context.Context, tr.Options, net.Addr, ssh.PublicKey) error
	Secret    func(context.Context, tr.Options, bool) (string, error)
	State     func(string)
}

type ownedConn struct {
	net.Conn
	owner *ssh.Client
}

func (c ownedConn) Close() error {
	err := c.Conn.Close()
	if c.owner != nil {
		if e := c.owner.Close(); err == nil {
			err = e
		}
	}
	return err
}

func (b Backend) state(s string) {
	if b.State != nil {
		b.State(s)
	}
}

func (b Backend) Dial(ctx context.Context, o tr.Options) (*ssh.Client, error) {
	if o.User == "" || o.Host == "" || b.Verify == nil {
		return nil, tr.Failure(tr.Unsupported, errors.New("provide a direct host, username and host verifier or select System OpenSSH"))
	}
	if o.Port == 0 {
		o.Port = 22
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	if len(o.Jumps) > 0 {
		var via *ssh.Client
		for i, hop := range o.Jumps {
			if hop.Port == 0 {
				hop.Port = 22
			}
			if hop.Timeout <= 0 {
				hop.Timeout = 10 * time.Second
			}
			var raw net.Conn
			var err error
			if via == nil {
				raw, err = (&net.Dialer{Timeout: hop.Timeout}).DialContext(ctx, "tcp", net.JoinHostPort(hop.Host, strconv.Itoa(int(hop.Port))))
			} else {
				hopCtx, cancel := context.WithTimeout(ctx, hop.Timeout)
				raw, err = via.DialContext(hopCtx, "tcp", net.JoinHostPort(hop.Host, strconv.Itoa(int(hop.Port))))
				cancel()
				if err == nil {
					raw = ownedConn{Conn: raw, owner: via}
				}
			}
			if err != nil {
				if via != nil {
					via.Close()
				}
				return nil, tr.Failure(tr.Network, err)
			}
			client, err := b.dial(ctx, hop, raw)
			if err != nil {
				if via != nil {
					via.Close()
				}
				return nil, err
			}
			via = client
			if i == len(o.Jumps)-1 {
				targetCtx, cancel := context.WithTimeout(ctx, o.Timeout)
				raw, err = via.DialContext(targetCtx, "tcp", net.JoinHostPort(o.Host, strconv.Itoa(int(o.Port))))
				cancel()
				if err != nil {
					via.Close()
					return nil, tr.Failure(tr.Network, err)
				}
				raw = ownedConn{Conn: raw, owner: via}
				client, err = b.dial(ctx, o, raw)
				if err != nil {
					via.Close()
					return nil, err
				}
				return client, nil
			}
		}
	}
	if o.Port == 0 {
		o.Port = 22
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	address := net.JoinHostPort(o.Host, strconv.Itoa(int(o.Port)))
	b.state("Connecting")
	raw, err := (&net.Dialer{Timeout: o.Timeout}).DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, tr.Failure(tr.Network, err)
	}
	return b.dial(ctx, o, raw)
}

func (b Backend) dial(ctx context.Context, o tr.Options, raw net.Conn) (*ssh.Client, error) {
	if o.Port == 0 {
		o.Port = 22
	}
	if o.Timeout <= 0 {
		o.Timeout = 10 * time.Second
	}
	address := net.JoinHostPort(o.Host, strconv.Itoa(int(o.Port)))
	stop := context.AfterFunc(ctx, func() { raw.Close() })
	defer stop()
	deadline := func() { raw.SetDeadline(time.Now().Add(o.Timeout)) }
	deadline()
	var failure error
	var err error
	var verified, submitted bool
	prompt := func(key bool) (string, error) {
		if !verified || b.Secret == nil {
			return "", errors.New("no credential available")
		}
		raw.SetDeadline(time.Time{})
		defer deadline()
		secret, err := b.Secret(ctx, o, key)
		if err != nil {
			failure = tr.Failure(tr.Authentication, err)
		}
		return secret, err
	}
	cfg := &ssh.ClientConfig{User: o.User, HostKeyAlgorithms: ssh.SupportedAlgorithms().HostKeys,
		HostKeyCallback: func(_ string, remote net.Addr, key ssh.PublicKey) error {
			b.state("Verifying host")
			raw.SetDeadline(time.Time{})
			defer deadline()
			if err := b.Verify(ctx, o, remote, key); err != nil {
				failure = tr.Failure(tr.HostKey, err)
				return failure
			}
			verified = true
			b.state("Authenticating")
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
	cfg.Auth = append(cfg.Auth, ssh.PasswordCallback(func() (string, error) {
		submitted = true
		return prompt(false)
	}))
	if b.Challenge != nil {
		cfg.Auth = append(cfg.Auth, ssh.KeyboardInteractive(func(name, instruction string, questions []string, echo []bool) ([]string, error) {
			if !verified || len(questions) != len(echo) {
				return nil, errors.New("invalid SSH challenge")
			}
			raw.SetDeadline(time.Time{})
			defer deadline()
			answers := make([]string, len(questions))
			for i, q := range questions {
				message := fmt.Sprintf("%s@%s · %s\n%s\n%s", o.User, address, name, instruction, q)
				answer, ok := b.Challenge(ctx, message, echo[i])
				if !ok {
					failure = tr.Failure(tr.Canceled, context.Canceled)
					return nil, failure
				}
				answers[i] = answer
			}
			return answers, nil
		}))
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
	raw.SetDeadline(time.Time{})
	return ssh.NewClient(conn, chans, requests), nil
}

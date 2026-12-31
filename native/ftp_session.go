package native

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"

	"kaliumterm/credential"
	"kaliumterm/i18n"
	"kaliumterm/storage"
)

// ftpState is what a fileSession keeps between FTP operations. FTP runs one at
// a time on a connection, so a transfer and browsing each take their own.
type ftpState struct {
	idle     []*ftpClient
	sessions tls.ClientSessionCache
	// What logged in, to connect again without asking. Never logged.
	user, password string
	known          bool
	plainOK        bool // the user accepted plain FTP
}

type ftpEndpoint struct {
	host, address string
	config        *tls.Config // nil for plain FTP
	implicit      bool
	// The saved login; a password only with a user name, as guessing whose it
	// is could lock an IBM i profile.
	user, password string
}

func (w *workspace) prepareFTP(target fileTarget) (ftpEndpoint, error) {
	var ep ftpEndpoint
	var host storage.Host
	port := target.Port
	if target.Host != "" {
		ok := false
		if w.store != nil {
			host, ok = w.store.Host(target.Host)
		}
		if !ok || host.Protocol != storage.Protocol5250 {
			return ep, errors.New(i18n.T("saved host not found"))
		}
		if host.ForwardID != "" {
			return ep, errors.New(i18n.T("this host is reached through a port forward: use Quick connect for its files"))
		}
		ep.host, port = host.Address, host.FTPPort
		var secretID string
		ep.user, secretID = midrangeLogin(host, w.store.Snapshot().Identities)
		if ep.user != "" {
			ep.password, _ = credential.Get(secretID)
		}
	} else {
		ep.user, ep.host, _ = cutUser(target.Destination)
	}
	ep.host = strings.Trim(ep.host, "[]")
	if ep.host == "" || strings.ContainsAny(ep.host, " \r\n\t/") {
		return ep, errors.New(i18n.T("enter an FTP hostname or IP address"))
	}
	switch target.FTP {
	case ftpExplicit, ftpPlain:
		port = cmp.Or(port, 21)
	case ftpImplicit:
		port, ep.implicit = cmp.Or(port, 990), true
	default:
		return ep, fmt.Errorf(i18n.T("unknown FTP security %q"), target.FTP)
	}
	ep.address = net.JoinHostPort(ep.host, strconv.Itoa(int(port)))
	var err error
	if ep.config, err = hostTLS(host, target.FTP != ftpPlain); ep.config != nil {
		ep.config.ServerName = ep.host
	}
	return ep, err
}

// ftpConnect returns a logged-in connection, an idle one or a new one.
func (f *fileSession) ftpConnect() (*ftpClient, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	state := &f.ftp
	for len(state.idle) > 0 {
		c := state.idle[len(state.idle)-1]
		state.idle = state.idle[:len(state.idle)-1]
		if time.Since(c.used) < sftpIdleTimeout {
			if _, _, err := c.cmd(2, "NOOP"); err == nil {
				return c, nil
			}
		}
		c.Close()
	}
	ep, err := f.w.prepareFTP(f.target)
	if err != nil {
		return nil, err
	}
	if ep.config == nil && !state.plainOK {
		if f.warn == nil || !f.warn(f.ctx) {
			return nil, errLoginCanceled
		}
		state.plainOK = true
	}
	if ep.config != nil {
		if state.sessions == nil {
			state.sessions = tls.NewLRUClientSessionCache(4)
		}
		ep.config.ClientSessionCache = state.sessions
	}
	triedSaved, again := false, false
	for {
		user, password := state.user, state.password
		if !state.known {
			if user = cmp.Or(ep.user, user); user == "" {
				ok := false
				if f.challenge != nil {
					user, ok = f.challenge(f.ctx, i18n.T("User name for %s", ep.host), true)
				}
				if user = strings.TrimSpace(user); !ok || user == "" {
					return nil, errLoginCanceled
				}
			}
			if ep.password != "" && !triedSaved {
				password, triedSaved = ep.password, true
			} else {
				if f.ask == nil {
					return nil, errLoginCanceled
				}
				ok := false
				if password, ok = f.ask(f.ctx, i18n.T("Password for %s@%s", user, ep.host), again); !ok {
					return nil, errLoginCanceled
				}
			}
		}
		c, err := dialFTP(f.ctx, ep.address, ep.config, ep.implicit)
		if err != nil {
			return nil, err
		}
		if err := c.login(user, password); err != nil {
			c.Close()
			if !errors.Is(err, errFTPLogin) {
				return nil, err
			}
			state.known, state.user, state.password = false, "", ""
			if f.ask == nil {
				return nil, err
			}
			again = true
			continue
		}
		state.known, state.user, state.password = true, user, password
		c.discard = func(name string) error {
			other, err := f.ftpConnect()
			if err != nil {
				return err
			}
			defer f.ftpDone(other)
			return other.Remove(name, false)
		}
		return c, nil
	}
}

// ftpDone keeps a connection for the next operation.
func (f *fileSession) ftpDone(c *ftpClient) {
	if c.broke || context.Cause(f.ctx) != nil {
		c.Close()
		return
	}
	c.used = time.Now()
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ftp.idle = append(f.ftp.idle, c)
}

// kind names a target's protocol, in window titles.
func (t fileTarget) kind() string {
	switch t.FTP {
	case "":
		return "SFTP"
	case ftpPlain:
		return "FTP"
	}
	return "FTPS"
}

package sshtransport

import "time"

type Options struct {
	Agent                     bool
	Host, User, KeyPath, Term string
	Port                      uint16
	Credentials               [3]string // host, identity, private key
	Keepalive, Timeout        time.Duration
	Jumps                     []Options
	Rule                      *Forward
}

type Forward struct {
	Kind, Bind, Destination string
}

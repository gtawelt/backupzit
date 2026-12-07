// Package syslogsend delivers text lines to a syslog server over UDP, TCP
// (octet counting, RFC 6587) or TLS, reconnecting when the server closed the
// connection and keeping a line until the server takes it.
package syslogsend

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"
)

// Config is the syslog server to send to.
type Config struct {
	Address  string `json:"address,omitempty"`  // host:port
	Protocol string `json:"protocol,omitempty"` // udp, tcp or tls
}

// Validate checks a configuration; an empty address (sending off) is valid.
func (a *Config) Validate() error {
	if a.Address == "" {
		return nil
	}
	host, port, err := net.SplitHostPort(a.Address)
	if err != nil || host == "" || port == "" {
		return errors.New("enter the syslog server as host:port, e.g. siem.example.com:514")
	}
	switch a.Protocol {
	case "udp", "tcp", "tls":
	default:
		return errors.New("choose UDP, TCP or TLS for the syslog server")
	}
	return nil
}

// Sender sends queued lines in order.
type Sender struct {
	mu   sync.Mutex
	cfg  Config
	conn net.Conn
	q    chan string
	log  func(msg string, kv ...any)
}

// New returns a sender with a queue of the given size; log reports an
// unreachable server (once per outage).
func New(queue int, log func(msg string, kv ...any)) *Sender {
	return &Sender{q: make(chan string, queue), log: log}
}

// Enqueue adds a line without blocking; it reports false when the queue is
// full (the caller keeps its own copy).
func (x *Sender) Enqueue(line string) bool {
	select {
	case x.q <- line:
		return true
	default:
		return false
	}
}

// Send writes one line now, connecting first if needed.
func (x *Sender) Send(line string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.cfg.Address == "" {
		return nil
	}
	if x.conn != nil && x.cfg.Protocol != "udp" && !streamOpen(x.conn) {
		_ = x.conn.Close() // the server closed it: a write would be lost
		x.conn = nil
	}
	if x.conn == nil {
		var c net.Conn
		var err error
		switch x.cfg.Protocol {
		case "tls":
			// Assigned through c: a failed tls dial returns a nil *tls.Conn,
			// which would be a non-nil net.Conn.
			var tc *tls.Conn
			tc, err = tls.DialWithDialer(&net.Dialer{Timeout: 10 * time.Second}, "tcp", x.cfg.Address, &tls.Config{MinVersion: tls.VersionTLS12})
			if err == nil {
				c = tc
			}
		default:
			c, err = net.DialTimeout(x.cfg.Protocol, x.cfg.Address, 10*time.Second)
		}
		if err != nil {
			return err
		}
		x.conn = c
	}
	msg := line
	if x.cfg.Protocol != "udp" {
		msg = fmt.Sprintf("%d %s", len(line), line) // octet counting (RFC 6587)
	}
	_ = x.conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := x.conn.Write([]byte(msg)); err != nil {
		_ = x.conn.Close()
		x.conn = nil
		return err
	}
	return nil
}

// streamOpen reports whether the syslog server still keeps the connection
// open. Syslog servers never send, so a read that times out means open; a
// write to a connection the server closed would succeed and be lost.
func streamOpen(c net.Conn) bool {
	_ = c.SetReadDeadline(time.Now().Add(time.Millisecond))
	_, err := c.Read(make([]byte, 1))
	_ = c.SetReadDeadline(time.Time{})
	var ne net.Error
	return errors.As(err, &ne) && ne.Timeout()
}

// Configure sets the server; a changed server drops the connection.
func (x *Sender) Configure(c Config) {
	x.mu.Lock()
	if x.conn != nil && x.cfg != c {
		_ = x.conn.Close()
		x.conn = nil
	}
	x.cfg = c
	x.mu.Unlock()
}

// Run sends queued lines until ctx ends.
func (x *Sender) Run(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case line := <-x.q:
			// Keep the entry until the server takes it; newer entries wait
			// in the queue meanwhile (the database keeps them in any case).
			for wait := time.Second; ; wait = min(2*wait, time.Minute) {
				err := x.Send(line)
				if err == nil {
					break
				}
				if wait == time.Second {
					x.log("audit log: syslog server not reachable", "err", err)
				}
				select {
				case <-ctx.Done():
					return
				case <-time.After(wait):
				}
			}
		}
	}
}

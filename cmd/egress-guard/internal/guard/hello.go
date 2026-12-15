package guard

import (
	"crypto/tls"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/sirupsen/logrus"
)

// maxHello bounds what the gate holds while a hello arrives, since Go's TLS server reads no handshake message over 64 KiB.
const maxHello = 64*1024 + 64

type helloInfo struct {
	serverName string
	encrypted  bool
}

// helloGate holds every byte the copy writes until a whole ClientHello has arrived and passed check, so a refused host receives none.
type helloGate struct {
	net.Conn
	check  func(helloInfo) error
	refuse func(reason string)
	log    *logrus.Entry
	expiry *time.Timer

	mu      sync.Mutex
	decided bool
	passed  bool
	pending []byte
}

// expire closes the tunnel when no hello has been judged in time, so a copy that never speaks holds no connection to its host open.
func (c *helloGate) expire() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.decided {
		c.decided = true
		c.log.WithField("reason", "no TLS hello arrived in time").Warn("egress guard closed a tunnel at its TLS hello")
		c.refuse(reasonHelloTimeout)
		_ = c.Close()
	}
}

func (c *helloGate) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.passed {
		return c.Conn.Write(p)
	}
	if c.decided {
		return 0, errors.New("the tunnel was closed at its TLS hello")
	}
	c.pending = append(c.pending, p...)
	hello, complete, err := readHello(c.pending)
	switch {
	case err == nil && !complete && len(c.pending) <= maxHello:
		return len(p), nil
	case err == nil && !complete:
		err = errors.New("no ClientHello arrived within the bytes the gate holds")
	case err == nil:
		err = c.check(hello)
	}
	c.expiry.Stop()
	c.decided = true
	if err != nil {
		c.log.WithField("reason", err.Error()).Warn("egress guard closed a tunnel at its TLS hello")
		c.refuse(reasonHelloRefused)
		return 0, err
	}
	c.passed = true
	held := c.pending
	c.pending = nil
	if _, err := c.Conn.Write(held); err != nil {
		return 0, err
	}
	return len(p), nil
}

// readHello parses buffered as the start of a TLS connection, reporting whether a whole ClientHello has arrived yet.
func readHello(buffered []byte) (helloInfo, bool, error) {
	replay := &replayConn{data: buffered}
	var hello *tls.ClientHelloInfo
	errSeen := errors.New("hello read")
	_ = tls.Server(replay, &tls.Config{GetConfigForClient: func(h *tls.ClientHelloInfo) (*tls.Config, error) {
		hello = h
		return nil, errSeen
	}}).Handshake()
	switch {
	case hello != nil:
		return helloInfo{serverName: strings.ToLower(hello.ServerName), encrypted: slices.Contains(hello.Extensions, encryptedClientHello)}, true, nil
	case replay.exhausted:
		return helloInfo{}, false, nil
	}
	return helloInfo{}, false, errors.New("the copy's first bytes are no TLS ClientHello")
}

// replayConn serves bytes already received to a TLS server reading a hello, and reports when that server wanted more.
type replayConn struct {
	data      []byte
	exhausted bool
}

func (r *replayConn) Read(p []byte) (int, error) {
	if len(r.data) == 0 {
		r.exhausted = true
		return 0, io.EOF
	}
	n := copy(p, r.data)
	r.data = r.data[n:]
	return n, nil
}

func (r *replayConn) Write(p []byte) (int, error)      { return len(p), nil }
func (r *replayConn) Close() error                     { return nil }
func (r *replayConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (r *replayConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (r *replayConn) SetDeadline(time.Time) error      { return nil }
func (r *replayConn) SetReadDeadline(time.Time) error  { return nil }
func (r *replayConn) SetWriteDeadline(time.Time) error { return nil }

package simenv

import (
	"errors"
	"fmt"
	"io"
	"sync"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// ErrRefused is the error of a Dial that nobody answers.
var ErrRefused = errors.New("connection refused")

// ErrReset is the error of a connection an injected fault cut off.
var ErrReset = errors.New("connection reset by peer")

// Peer is the simulated program at the other end of a connection.
type Peer interface {
	// Receive takes the bytes of one Send and returns the peer's
	// answer, if any, and whether it closes the connection after it.
	Receive(p []byte) (reply []byte, closed bool)
}

// PeerFunc is a Peer made of one function.
type PeerFunc func(p []byte) (reply []byte, closed bool)

// Receive implements Peer.
func (f PeerFunc) Receive(p []byte) ([]byte, bool) { return f(p) }

// Listener is a simulated program that listens on a loopback address.
type Listener struct {
	// Accept returns the peer of a new connection.
	Accept func() Peer
	// After is how long after the start of the run it begins to listen:
	// a program that is still starting refuses connections.
	After time.Duration
}

// Net is the simulated env.Net. It never waits: an answer has arrived
// as soon as the bytes it answers were sent, and a Wake that nothing
// answers moves the virtual clock to its deadline.
type Net struct {
	mu        sync.Mutex
	clock     *Clock
	start     time.Time
	listeners map[string]Listener
	faults    Faults
	rng       env.SplitMix64
	dials     int
}

// NewNet returns a network on which listeners listen, by address
// (HOST:PORT). seed and faults drive fault injection.
func NewNet(clock *Clock, listeners map[string]Listener, seed uint64,
	faults Faults,
) *Net {
	n := &Net{clock: clock, start: clock.Now(), faults: faults,
		listeners: map[string]Listener{},
		rng:       env.SplitMix64{State: seed ^ netSalt}}
	for _, a := range sortedKeys(listeners) {
		addr, err := env.Loopback(a)
		if err != nil {
			panic("simenv: " + err.Error())
		}
		n.listeners[addr] = listeners[a]
	}
	return n
}

// Dials returns the number of calls of Dial.
func (n *Net) Dials() int {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dials
}

func (n *Net) draw(r Rate) bool {
	return r != 0 && n.rng.Uint64()%1000 < uint64(r)
}

// Dial implements env.Net.
func (n *Net) Dial(addr string) (env.NetConn, error) {
	addr, err := env.Loopback(addr)
	if err != nil {
		return nil, err
	}
	n.mu.Lock()
	defer n.mu.Unlock()
	n.dials++
	l, ok := n.listeners[addr]
	if !ok || n.clock.Now().Before(n.start.Add(l.After)) ||
		n.draw(n.faults.Refuse) {
		return nil, fmt.Errorf("dial tcp %s: %w", addr, ErrRefused)
	}
	return &netConn{net: n, peer: l.Accept()}, nil
}

type netConn struct {
	net  *Net
	peer Peer
	buf  []byte
	err  error // the end of the connection, after buf
}

func (c *netConn) Send(p []byte) error {
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	if c.err != nil {
		return c.err
	}
	if c.net.draw(c.net.faults.Drop) {
		// Some of the last answer may be cut off too.
		c.buf = c.buf[:c.net.cut(len(c.buf)+1)]
		c.err = ErrReset
		return c.err
	}
	reply, closed := c.peer.Receive(append([]byte(nil), p...))
	if c.net.draw(c.net.faults.Stall) {
		// The peer hangs: neither an answer nor an end.
		c.peer = PeerFunc(func([]byte) ([]byte, bool) {
			return nil, false
		})
		return nil
	}
	c.buf = append(c.buf, reply...)
	if closed {
		c.err = io.EOF
	}
	return nil
}

// cut draws a length in [0, n).
func (n *Net) cut(k int) int { return int(n.rng.Uint64() % uint64(k)) }

func (c *netConn) Recv() ([]byte, error) {
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	if len(c.buf) == 0 {
		return nil, c.err
	}
	k := len(c.buf)
	if k > 1 && c.net.draw(c.net.faults.Split) {
		k = 1 + c.net.cut(k-1)
	}
	b := append([]byte(nil), c.buf[:k]...)
	c.buf = c.buf[k:]
	return b, nil
}

func (c *netConn) Wake(d time.Duration) <-chan time.Time {
	c.net.mu.Lock()
	has := len(c.buf) > 0 || c.err != nil
	c.net.mu.Unlock()
	w := make(chan time.Time, 1)
	if !has {
		if d <= 0 {
			return w // nothing will ever arrive
		}
		c.net.clock.Advance(d)
	}
	w <- c.net.clock.Now()
	return w
}

func (c *netConn) Close() error {
	c.net.mu.Lock()
	defer c.net.mu.Unlock()
	c.buf, c.err = nil, io.EOF
	return nil
}

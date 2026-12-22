package env

import (
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// Net is the network door: connections to programs on this machine and
// nothing else (#76, #102). It dials loopback addresses only, so no
// GoHard command can reach another host. The one user is the waveform
// control protocol client of the language server (internal/wcp).
type Net interface {
	// Dial connects to addr ("127.0.0.1:54321"), which must pass
	// Loopback. It waits at most NetTimeout.
	Dial(addr string) (NetConn, error)
}

// NetConn is one connection. Its methods never wait for the peer longer
// than NetTimeout, so a peer that hangs cannot hang GoHard. It may be
// used from one goroutine.
type NetConn interface {
	// Send writes all of p or fails.
	Send(p []byte) error
	// Recv returns everything that has arrived, without waiting: nil
	// and no error when nothing has. Once the connection has ended and
	// everything that arrived before was returned, it returns io.EOF or
	// the error that ended it, every time.
	Recv() ([]byte, error)
	// Wake returns a channel that gets one value as soon as Recv has
	// something to return, or after d when d > 0. Only the channel of
	// the last call is live.
	Wake(d time.Duration) <-chan time.Time
	// Close ends the connection.
	Close() error
}

// NetTimeout bounds Dial and Send.
const NetTimeout = 2 * time.Second

// ErrNotLoopback is the error of Loopback and Net.Dial for an address
// of another machine.
var ErrNotLoopback = errors.New("not a loopback address")

// Loopback checks that addr is HOST:PORT with a loopback IP address or
// localhost, and returns the address to dial. localhost is 127.0.0.1:
// no name is ever looked up, so none can lead off the machine.
func Loopback(addr string) (string, error) {
	if p, ok := strings.CutPrefix(addr, "localhost:"); ok {
		addr = "127.0.0.1:" + p
	}
	a, err := netip.ParseAddrPort(addr)
	if err != nil || a.Port() == 0 {
		return "", fmt.Errorf("%q is not HOST:PORT with an IP address "+
			"or localhost", addr)
	}
	if !a.Addr().Unmap().IsLoopback() {
		return "", fmt.Errorf("%s: %w", addr, ErrNotLoopback)
	}
	return a.String(), nil
}

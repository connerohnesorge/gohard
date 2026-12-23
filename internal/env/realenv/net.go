package realenv

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
)

// loopback is the real env.Net. It is the only code in GoHard that uses
// package net.
type loopback struct{}

// maxUnread is how much a connection buffers before it stops reading,
// so a peer cannot fill the memory.
const maxUnread = 4 << 20

func (loopback) Dial(addr string) (env.NetConn, error) {
	addr, err := env.Loopback(addr)
	if err != nil {
		return nil, err
	}
	d := net.Dialer{Timeout: env.NetTimeout}
	c, err := d.DialContext(context.Background(), "tcp", addr)
	if err != nil {
		return nil, err
	}
	n := &netConn{c: c}
	n.room = sync.NewCond(&n.mu)
	go n.read()
	return n, nil
}

// netConn reads in a goroutine of its own, which ends when the
// connection does.
type netConn struct {
	c      net.Conn
	mu     sync.Mutex
	room   *sync.Cond
	buf    []byte
	err    error // what ended the connection
	closed bool
	wake   chan time.Time // capacity 1; nil: nobody waits
	timer  *time.Timer
}

func (n *netConn) read() {
	p := make([]byte, 64<<10)
	for {
		k, err := n.c.Read(p)
		n.mu.Lock()
		n.buf = append(n.buf, p[:k]...)
		if err != nil {
			n.err = err
			if errors.Is(err, net.ErrClosed) {
				n.err = io.EOF
			}
		}
		n.signal(n.wake)
		for err == nil && len(n.buf) > maxUnread && !n.closed {
			n.room.Wait()
		}
		n.mu.Unlock()
		if err != nil {
			return
		}
	}
}

// signal wakes the waiter of w if it is still the live one.
func (n *netConn) signal(w chan time.Time) {
	if w == nil || w != n.wake {
		return
	}
	n.wake = nil
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	w <- time.Now()
}

func (n *netConn) Send(p []byte) error {
	if err := n.c.SetWriteDeadline(time.Now().Add(
		env.NetTimeout)); err != nil {
		return err
	}
	_, err := n.c.Write(p)
	return err
}

func (n *netConn) Recv() ([]byte, error) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.buf) == 0 {
		return nil, n.err
	}
	b := n.buf
	n.buf = nil
	n.room.Signal()
	return b, nil
}

func (n *netConn) Wake(d time.Duration) <-chan time.Time {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.timer != nil {
		n.timer.Stop()
		n.timer = nil
	}
	w := make(chan time.Time, 1)
	n.wake = w
	if len(n.buf) > 0 || n.err != nil {
		n.signal(w)
	} else if d > 0 {
		n.timer = time.AfterFunc(d, func() {
			n.mu.Lock()
			defer n.mu.Unlock()
			n.signal(w)
		})
	}
	return w
}

func (n *netConn) Close() error {
	n.mu.Lock()
	n.closed = true
	n.room.Signal()
	n.mu.Unlock()
	return n.c.Close()
}

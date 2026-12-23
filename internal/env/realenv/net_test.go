package realenv

import (
	"bytes"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// collect receives until n bytes arrived or the connection ended.
func collect(t *testing.T, c env.NetConn, n int) ([]byte, error) {
	t.Helper()
	var got []byte
	for len(got) < n {
		<-c.Wake(10 * time.Second)
		b, err := c.Recv()
		if err != nil {
			return got, err
		}
		if len(b) == 0 {
			t.Fatalf("nothing arrived after %d of %d bytes", len(got), n)
		}
		got = append(got, b...)
	}
	return got, nil
}

func TestNet(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	big := bytes.Repeat([]byte("waves"), 1<<20)
	go func() {
		s, err := l.Accept()
		if err != nil {
			return
		}
		p := make([]byte, 5)
		_, _ = io.ReadFull(s, p)
		_, _ = s.Write(p)
		_, _ = io.ReadFull(s, p)
		_, _ = s.Write(big)
		_ = s.Close()
	}()
	d := New(Options{}).Net
	c, err := d.Dial(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if b, err := c.Recv(); b != nil || err != nil {
		t.Fatalf("Recv before anything arrived: %q, %v", b, err)
	}
	// A silent peer: the timeout fires and Recv still has nothing.
	<-c.Wake(time.Millisecond)
	if b, err := c.Recv(); b != nil || err != nil {
		t.Fatalf("Recv after the timeout: %q, %v", b, err)
	}
	if err := c.Send([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if b, err := collect(t, c, 5); string(b) != "hello" || err != nil {
		t.Fatalf("got %q, %v", b, err)
	}
	// More than maxUnread, then the end.
	if err := c.Send([]byte("again")); err != nil {
		t.Fatal(err)
	}
	if b, err := collect(t, c, len(big)); !bytes.Equal(b, big) ||
		err != nil {
		t.Fatalf("got %d bytes, %v", len(b), err)
	}
	for range 2 {
		if _, err := collect(t, c, 1); !errors.Is(err, io.EOF) {
			t.Fatalf("after the end: %v, want EOF", err)
		}
	}
}

func TestNetRefuses(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	_ = l.Close()
	d := New(Options{}).Net
	if _, err := d.Dial(addr); err == nil {
		t.Error("dialed an address nobody listens on")
	}
	if _, err := d.Dial("192.0.2.1:80"); !errors.Is(err,
		env.ErrNotLoopback) {
		t.Errorf("dialed another host: %v", err)
	}
	if _, err := d.Dial("example.com:80"); err == nil {
		t.Error("dialed a name")
	}
}

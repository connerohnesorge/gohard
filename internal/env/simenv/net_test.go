package simenv_test

import (
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
)

const echoAddr = "127.0.0.1:7"

// echo answers with what it gets and closes after "bye".
func echo() simenv.Peer {
	return simenv.PeerFunc(func(p []byte) ([]byte, bool) {
		return p, string(p) == "bye"
	})
}

func echoNet(seed uint64, f simenv.Faults) *simenv.Sim {
	return simenv.New(simenv.Options{Seed: seed, Faults: f,
		Listeners: map[string]simenv.Listener{
			echoAddr: {Accept: echo, After: time.Second}}})
}

func TestNet(t *testing.T) {
	s := echoNet(0, simenv.Faults{})
	n := s.Env().Net
	if _, err := n.Dial(echoAddr); !errors.Is(err, simenv.ErrRefused) {
		t.Fatalf("a program that is not up yet answered: %v", err)
	}
	s.Clock.Advance(time.Second)
	if _, err := n.Dial("127.0.0.1:8"); !errors.Is(err,
		simenv.ErrRefused) {
		t.Fatalf("nobody listens on port 8: %v", err)
	}
	if _, err := n.Dial("10.0.0.1:7"); !errors.Is(err,
		env.ErrNotLoopback) {
		t.Fatalf("dialed another host: %v", err)
	}
	c, err := n.Dial("localhost:7")
	if err != nil {
		t.Fatal(err)
	}
	if b, err := c.Recv(); b != nil || err != nil {
		t.Fatalf("Recv = %q, %v before anything arrived", b, err)
	}
	at := s.Clock.Now()
	<-c.Wake(3 * time.Second)
	if d := s.Clock.Now().Sub(at); d != 3*time.Second {
		t.Fatalf("a silent peer took %v, want the timeout", d)
	}
	if err := c.Send([]byte("hi")); err != nil {
		t.Fatal(err)
	}
	<-c.Wake(0)
	if b, err := c.Recv(); string(b) != "hi" || err != nil {
		t.Fatalf("Recv = %q, %v", b, err)
	}
	if err := c.Send([]byte("bye")); err != nil {
		t.Fatal(err)
	}
	if b, err := c.Recv(); string(b) != "bye" || err != nil {
		t.Fatalf("Recv = %q, %v", b, err)
	}
	for range 2 {
		<-c.Wake(0)
		if _, err := c.Recv(); !errors.Is(err, io.EOF) {
			t.Fatalf("after the end: %v, want EOF", err)
		}
	}
	if err := c.Send([]byte("x")); err == nil {
		t.Fatal("Send after the end did not fail")
	}
}

// netLog drives one connection and writes down what happened.
func netLog(seed uint64, f simenv.Faults) string {
	s := echoNet(seed, f)
	s.Clock.Advance(time.Second)
	var log []string
	c, err := s.Env().Net.Dial(echoAddr)
	if err != nil {
		return err.Error()
	}
	for _, m := range []string{"one", "two", "three", "bye"} {
		if err := c.Send([]byte(m)); err != nil {
			log = append(log, "send: "+err.Error())
		}
		got := ""
		for {
			<-c.Wake(time.Second)
			b, err := c.Recv()
			if err != nil {
				got += "|" + err.Error()
			}
			if len(b) == 0 {
				break
			}
			got += "|" + string(b)
		}
		log = append(log, m+got)
	}
	return strings.Join(log, "\n")
}

// TestNetFaults: every fault shows at some seed, the same seed gives
// the same run, and no run hangs.
func TestNetFaults(t *testing.T) {
	for _, c := range []struct {
		name, want string
		f          simenv.Faults
	}{
		{"refuse", "connection refused", simenv.Faults{Refuse: 300}},
		{"drop", "reset by peer", simenv.Faults{Drop: 300}},
		{"stall", "\ntwo\n", simenv.Faults{Stall: 300}},
		{"split", "|t|hree", simenv.Faults{Split: 500}},
	} {
		var logs []string
		for seed := range uint64(40) {
			a, b := netLog(seed, c.f), netLog(seed, c.f)
			if a != b {
				t.Fatalf("%s, seed %d: two runs differ:\n%s\n\n%s",
					c.name, seed, a, b)
			}
			logs = append(logs, a)
		}
		if !slices.ContainsFunc(logs, func(l string) bool {
			return strings.Contains(l, c.want)
		}) {
			t.Errorf("%s: no seed shows %q", c.name, c.want)
		}
	}
}

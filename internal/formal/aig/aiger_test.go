package aig

import (
	"bytes"
	"strings"
	"testing"
)

const toggle = `aag 7 2 1 2 4
2
4
6 8 1
6
7
8 4 10
10 13 15
12 2 6
14 3 7
i0 enable
i1 reset
l0 Q
o0 Q
o1 !Q
c
a comment
`

// TestReadASCII reads a toggle flip-flop with enable and reset whose
// AND lines are not in order, as the format allows.
func TestReadASCII(t *testing.T) {
	g, err := Read([]byte(toggle))
	if err != nil {
		t.Fatal(err)
	}
	if len(g.Inputs) != 2 || g.Inputs[1].Name != "reset" ||
		len(g.Latches) != 1 || g.Latches[0].Name != "Q" ||
		g.Latches[0].Init != Init1 || len(g.Outputs) != 2 ||
		g.Outputs[1].Name != "!Q" || g.NumAnds() != 4 {
		t.Fatalf("%+v", g)
	}
	s := NewSim(g)
	s.SetLatch(0, 0b0101)
	s.SetInput(0, 0b0011) // enable
	s.SetInput(1, 0b1111) // reset is active low
	s.Eval()
	s.Step()
	s.Eval()
	if v := s.Value(g.Outputs[0].Lit) & 15; v != 0b0110 {
		t.Errorf("Q = %04b, want 0110", v)
	}
	g.OutputsAsBad()
	if len(g.Outputs) != 0 || len(g.Props) != 2 ||
		g.Props[0].Kind != Bad {
		t.Errorf("OutputsAsBad: %+v", g.Props)
	}
}

// TestWrite pins the bytes of both forms.
func TestWrite(t *testing.T) {
	g := New()
	x := g.AddInput("x")
	l := g.AddLatch("l", InitFree)
	m := g.AddLatch("", Init1)
	g.SetNext(l, g.And(x, m.Not()))
	g.SetNext(m, True)
	g.AddBad("p", l)
	g.AddCover("c\nd", l.Not())
	g.AddJustice("j", l, m)
	want := `aag 4 1 2 0 1 2 0 1
2
4 8 4
6 1 1
4
5
2
4
6
8 7 2
i0 x
l0 l
b0 p
b1 cover c d
j0 j
`
	if got := string(g.ASCII()); got != want {
		t.Errorf("ASCII:\n%s", got)
	}
	want = "aig 4 1 2 0 1 2 0 1\n8 4\n1 1\n4\n5\n2\n4\n6\n\x01\x05" +
		want[strings.Index(want, "i0"):]
	if got := string(g.Binary()); got != want {
		t.Errorf("binary:\n%q\nwant\n%q", got, want)
	}
}

// TestRoundTrip: a written graph reads back as the same graph, in both
// forms, with names and resets.
func TestRoundTrip(t *testing.T) {
	for seed := range uint64(100) {
		g := randomGraph(seed, int(seed%7), int(seed%11), int(seed))
		a, b := g.ASCII(), g.Binary()
		for _, data := range [][]byte{a, b} {
			h, err := Read(data)
			if err != nil {
				t.Fatalf("seed %d: %v", seed, err)
			}
			if !bytes.Equal(h.ASCII(), a) || !bytes.Equal(h.Binary(), b) {
				t.Fatalf("seed %d: the graph changed", seed)
			}
		}
	}
}

func TestReadErrors(t *testing.T) {
	for _, c := range []struct{ name, in, want string }{
		{"empty", "", "not an AIGER"},
		{"magic", "aog 0 0 0 0 0\n", "not an AIGER"},
		{"short header", "aag 1 0\n", "expected ' '"},
		{"sections too large", "aag 1 1 1 0 0\n2\n4 2\n", "variable count"},
		{"binary gap", "aig 2 1 0 0 0\n", "variable count"},
		{"huge", "aig 99999999999999999999 0 0 0 0\n", "larger than"},
		{"many inputs", "aig 999999999 999999999 0 0 0\n", "larger than"},
		{"input twice", "aag 2 2 0 0 0\n2\n2\n", "cannot be defined"},
		{"negated input", "aag 1 1 0 0 0\n3\n", "cannot be defined"},
		{"constant input", "aag 1 1 0 0 0\n0\n", "cannot be defined"},
		{"undefined output", "aag 1 0 0 1 0\n2\n", "not defined"},
		{"undefined next", "aag 2 0 1 0 0\n2 4\n", "not defined"},
		{"undefined fanin", "aag 2 0 0 0 1\n2 4 1\n", "not defined"},
		{"output out of range", "aag 1 0 0 1 0\n9\n", "larger than 3"},
		{"reset", "aag 1 0 1 0 0\n2 2 3\n", "not a reset"},
		{"cycle", "aag 2 0 0 0 2\n2 4 1\n4 2 1\n", "depends on itself"},
		{"self", "aag 1 0 0 0 1\n2 2 1\n", "depends on itself"},
		{"AND twice", "aag 2 0 0 0 2\n2 1 1\n2 1 1\n", "cannot be"},
		{"cut ANDs", "aig 1 0 0 0 1\n\x02", "cut short"},
		{"zero delta", "aig 1 0 0 0 1\n\x00\x00", "above its fanins"},
		{"delta below zero", "aig 1 0 0 0 1\n\x01\x05", "above its"},
		{"long delta", "aig 1 0 0 0 1\n\xff\xff\xff\xff\xff\x01",
			"too large"},
		{"symbol kind", "aag 0 0 0 0 0\nx0 a\n", "expected a symbol"},
		{"symbol index", "aag 0 0 0 0 0\ni0 a\n", "no i0"},
		{"symbol twice", "aag 1 1 0 0 0\n2\ni0 a\ni0 b\n", "twice"},
		{"cut symbol", "aag 1 1 0 0 0\n2\ni0 a", "cut short"},
		{"cut justice", "aag 0 0 0 0 0 0 0 1\n5\n0\n", "expected a num"},
	} {
		_, err := Read([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: error %v, want %q", c.name, err, c.want)
		}
	}
	if _, err := ReadLimit([]byte("aig 9 9 0 0 0\n"), 8); err == nil {
		t.Error("the limit is not applied")
	}
}

// FuzzAIGER: Read never panics, and what it accepts is stable under
// writing and reading.
func FuzzAIGER(f *testing.F) {
	f.Add([]byte(toggle))
	for seed := range uint64(4) {
		g := randomGraph(seed, 3, 4, 20)
		f.Add(g.ASCII())
		f.Add(g.Binary())
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		g, err := ReadLimit(data, 1<<12)
		if err != nil {
			return
		}
		a := g.ASCII()
		for _, d := range [][]byte{a, g.Binary()} {
			h, err := ReadLimit(d, 1<<12)
			if err != nil {
				t.Fatalf("a written file does not read: %v\n%q", err, d)
			}
			if !bytes.Equal(h.ASCII(), a) {
				t.Fatalf("the graph changed:\n%s\n%s", a, h.ASCII())
			}
		}
	})
}

// TestCoverName: a name from the user's design never turns a bad state
// into a cover target.
func TestCoverName(t *testing.T) {
	names := []string{
		"cover x", "bad cover x", "bad bad cover x", "bad x", "bad ",
		"cover ", "x",
	}
	g := New()
	in := g.AddInput("in")
	for _, n := range names {
		g.AddBad(n, in)
		g.AddCover(n, in)
	}
	for _, data := range [][]byte{g.ASCII(), g.Binary()} {
		r, err := Read(data)
		if err != nil {
			t.Fatal(err)
		}
		for i, p := range r.Props {
			if p != g.Props[i] {
				t.Errorf("%+v reads back as %+v", g.Props[i], p)
			}
		}
	}
}

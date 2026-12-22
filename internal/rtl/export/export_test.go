package export_test

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// texts gives every file of a random design a text that its origins
// point into.
func texts(span.FileID) *span.Index {
	return span.NewIndex([]byte("a\nbc\ndé"))
}

// strip removes what a netlist does not hold: the type table, aliases,
// notes, file hashes.
func strip(d *rtl.Design) *rtl.Design {
	out := *d
	out.Types, out.Files, out.Modules = nil, nil, nil
	for _, f := range d.Files {
		out.Files = append(out.Files, rtl.File{Path: f.Path})
	}
	for _, m := range d.Modules {
		n := *m
		n.Aliases, n.Notes = nil, nil
		n.Nets = append([]rtl.Net(nil), m.Nets...)
		for i := range n.Nets {
			n.Nets[i].Type = ""
		}
		out.Modules = append(out.Modules, &n)
	}
	return &out
}

func random(t testing.TB, seed uint64, c rtltest.Config) *rtl.Design {
	t.Helper()
	d := rtltest.Random(seed, c)
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if _, err := export.Normalize(d); crossNew(err) {
		for _, m := range d.Modules {
			for i := range m.Cells {
				tame(m.Cells[i].Mem)
			}
		}
	}
	return d
}

func tame(m *rtl.Memory) {
	if m == nil {
		return
	}
	for i := range m.Reads {
		for j, c := range m.Reads[i].Collide {
			if c == rtl.ReadNew {
				m.Reads[i].Collide[j] = rtl.ReadX
			}
		}
	}
}

// crossNew reports a design that Normalize must refuse: a read port
// that sees the new data of a write port with another clock.
func crossNew(err error) bool {
	return err != nil && strings.Contains(err.Error(), "another clock")
}

// TestRTLILRoundTrip: reading the RTLIL back gives the normalized
// design, for random designs with everything in them.
func TestRTLILRoundTrip(t *testing.T) {
	opts := export.Options{Texts: texts, Root: "tb.dut"}
	for seed := range uint64(600) {
		d := random(t, seed, rtltest.All)
		norm, err := export.Normalize(d)
		if err != nil {
			t.Fatal(err)
		}
		if err := rtl.Validate(norm); err != nil {
			t.Fatalf("seed %d: Normalize: %v", seed, err)
		}
		again, err := export.Normalize(norm)
		if err != nil || !bytes.Equal(rtl.Encode(again),
			rtl.Encode(norm)) {
			t.Fatalf("seed %d: Normalize is not idempotent", seed)
		}
		text, err := export.RTLIL(d, opts)
		if err != nil {
			t.Fatal(err)
		}
		n, err := export.ReadRTLIL(text)
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, text)
		}
		if !bytes.Equal(n.RTLIL(), text) {
			t.Fatalf("seed %d: the text changes", seed)
		}
		back, err := n.Design("", export.ReadOptions{
			Files: strip(d).Files, Texts: texts, Root: "tb.dut",
		})
		if err != nil {
			t.Fatalf("seed %d: %v\n%s", seed, err, text)
		}
		got, want := rtl.Encode(back), rtl.Encode(strip(norm))
		if !bytes.Equal(got, want) {
			t.Fatalf("seed %d: %s", seed, firstDiff(got, want))
		}
	}
}

func firstDiff(got, want []byte) string {
	g, w := strings.Split(string(got), "\n"), strings.Split(string(want), "\n")
	for i := range g {
		if i >= len(w) || g[i] != w[i] {
			x := "nothing"
			if i < len(w) {
				x = w[i]
			}
			return fmt.Sprintf("line %d\ngot  %s\nwant %s", i+1, g[i], x)
		}
	}
	return "too short"
}

// refines runs gold and gate on the same random inputs and checks the
// one-way rule on every output: where gold is defined, gate has the
// same value. It returns the number of defined bits compared.
func refines(gold, gate *rtl.Design, seed uint64, cycles int) (int, error) {
	pa, err := cycle.Compile(gold, gold.Top, cycle.Options{})
	if err != nil {
		return 0, err
	}
	pb, err := cycle.Compile(gate, gate.Top, cycle.Options{})
	if err != nil {
		return 0, err
	}
	a, b := pa.New(), pb.New()
	m := gold.Module(gold.Top)
	g := rtltest.NewRand(seed)
	n := 0
	for i := range cycles {
		for _, p := range m.Ports {
			net := m.Net(p.Net)
			if p.Dir != rtl.In || i > 0 && g.Bool(3) {
				continue
			}
			c := g.Const(net.Width, "01")
			if !a.Set(pa.Net(net.Name), c) || !b.Set(pb.Net(net.Name), c) {
				return n, fmt.Errorf("cannot set %s", net.Name)
			}
		}
		if err := errors.Join(a.Settle(), b.Settle()); err != nil {
			return n, err
		}
		for _, p := range m.Ports {
			net := m.Net(p.Net)
			if p.Dir != rtl.Out {
				continue
			}
			x, y := a.Get(pa.Net(net.Name)), b.Get(pb.Net(net.Name))
			for k := range net.Width {
				if x.Bit(k) == rtl.X {
					continue
				}
				n++
				if x.Bit(k) != y.Bit(k) {
					return n, fmt.Errorf("step %d: %s is %s, want %s",
						i, net.Name, y, x)
				}
			}
		}
	}
	return n, nil
}

// noLoops is everything but combinational cycles, in which a rewritten
// design may be less certain.
var noLoops = rtltest.Config{
	Hier: true, Mems: true, Latches: true, Clocks: true, Tri: true,
}

// TestNormalizeRefines: normalizing does not change what a design does.
func TestNormalizeRefines(t *testing.T) {
	compared := 0
	for seed := range uint64(300) {
		d := random(t, seed, noLoops)
		norm, err := export.Normalize(d)
		if err != nil {
			t.Fatal(err)
		}
		n, err := refines(d, norm, seed, 40)
		if errors.Is(err, cycle.ErrUnsettled) {
			continue
		}
		if err != nil {
			t.Errorf("seed %d: %v", seed, err)
		}
		compared += n
	}
	if compared < 10000 {
		t.Errorf("only %d bits compared", compared)
	}
}

// TestJSONRefines: the design read back from the JSON netlist behaves
// like the original.
func TestJSONRefines(t *testing.T) {
	compared := 0
	for seed := range uint64(300) {
		d := random(t, seed, noLoops)
		text, err := export.JSON(d, export.Options{Texts: texts})
		if err != nil {
			t.Fatal(err)
		}
		n, err := export.ReadJSON(text)
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		back, err := n.Design("", export.ReadOptions{})
		if err != nil {
			t.Fatalf("seed %d: %v", seed, err)
		}
		c, err := refines(d, back, seed, 40)
		if errors.Is(err, cycle.ErrUnsettled) {
			continue
		}
		if err != nil {
			t.Errorf("seed %d: %v", seed, err)
		}
		compared += c
	}
	if compared < 10000 {
		t.Errorf("only %d bits compared", compared)
	}
}

package gates_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/gates"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

const limit = 1 << 16

func isGate(k rtl.Kind) bool {
	switch k {
	case rtl.Not, rtl.And, rtl.Or, rtl.Xor, rtl.Mux:
		return true
	}
	return !k.Comb()
}

// check rewrites d and compares the behaviour.
func check(
	t *testing.T, seed uint64, d *rtl.Design,
	f func(*rtl.Design) (*rtl.Design, error),
) int {
	t.Helper()
	before := string(rtl.Encode(d))
	g, err := f(d)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if err := rtl.Validate(g); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if string(rtl.Encode(d)) != before {
		t.Fatalf("seed %d: the design changed", seed)
	}
	n, unknown, err := rtltest.Refines(d, g, seed, 30)
	if errors.Is(err, cycle.ErrUnsettled) {
		return 0
	}
	if err != nil || unknown > 0 {
		t.Fatalf("seed %d: %d bits unknown, %v\n%s", seed, unknown, err,
			before)
	}
	return n
}

// TestSplit: the gates of random designs refine the operators.
func TestSplit(t *testing.T) {
	n := 0
	for seed := range uint64(160) {
		d := rtltest.Random(seed, rtltest.Config{
			Hier: true, Mems: true, Latches: true, Defined: seed%2 == 0,
		})
		n += check(t, seed, d, func(d *rtl.Design) (*rtl.Design, error) {
			g, err := gates.Split(d, limit)
			if err == nil {
				for _, m := range g.Modules {
					for i := range m.Cells {
						c := &m.Cells[i]
						if !isGate(c.Kind) || c.Kind.Comb() &&
							m.Net(c.Y).Width != 1 {
							t.Fatalf("%s left", c.Name)
						}
					}
				}
			}
			return g, err
		})
	}
	if n < 12000 {
		t.Errorf("only %d bits compared", n)
	}
}

// TestSplitKinds runs every operator alone on random operands, signed
// and unsigned, narrow and wide.
func TestSplitKinds(t *testing.T) {
	for _, k := range rtl.Kinds() {
		if !k.Comb() {
			continue
		}
		n := 0
		for seed := range uint64(12) {
			d := rtltest.Single(seed, k)
			if err := rtl.Validate(d); err != nil {
				t.Fatalf("%s: %v", k, err)
			}
			n += check(t, seed, d, func(d *rtl.Design) (*rtl.Design, error) {
				return gates.Split(d, limit)
			})
		}
		if n < 150 {
			t.Errorf("%s: only %d bits compared", k, n)
		}
	}
}

// TestMemories: registers behave like the memory they replace.
func TestMemories(t *testing.T) {
	n := 0
	for seed := range uint64(200) {
		d := rtltest.Random(seed, rtltest.Config{
			Mems: true, Cells: 8, Clocks: seed%5 == 0,
			Defined: seed%2 == 0,
		})
		if _, err := gates.Memories(d, limit); err != nil {
			if !strings.Contains(err.Error(), "clock") {
				t.Fatal(err)
			}
			rtltest.OneWriteClock(d)
		}
		n += check(t, seed, d, func(d *rtl.Design) (*rtl.Design, error) {
			return gates.Memories(d, limit)
		})
	}
	if n < 8000 {
		t.Errorf("only %d bits compared", n)
	}
}

func TestLimits(t *testing.T) {
	d := rtltest.Single(1, rtl.Mul)
	if _, err := gates.Split(d, 1); err == nil {
		t.Error("Split ignores its limit")
	}
	d = rtltest.Random(1, rtltest.Config{Mems: true})
	if _, err := gates.Memories(d, 1); err == nil {
		t.Error("Memories ignores its limit")
	}
}

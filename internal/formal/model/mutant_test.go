package model_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
)

// A mutant changes one cell and reports whether it applies.
type mutant struct {
	name string
	do   func(c *rtl.Cell) bool
}

func kind(from, to rtl.Kind) mutant {
	return mutant{from.String() + " to " + to.String(),
		func(c *rtl.Cell) bool {
			ok := c.Kind == from
			if ok {
				c.Kind = to
			}
			return ok
		}}
}

func reg(name string, f func(r *rtl.Reg) bool) mutant {
	return mutant{name, func(c *rtl.Cell) bool {
		return c.Kind == rtl.Dff && f(c.Reg)
	}}
}

func read(name string, f func(r *rtl.ReadPort) bool) mutant {
	return mutant{name, func(c *rtl.Cell) bool {
		if c.Mem == nil {
			return false
		}
		ok := false
		for i := range c.Mem.Reads {
			ok = f(&c.Mem.Reads[i]) || ok
		}
		return ok
	}}
}

func write(name string, f func(w *rtl.WritePort) bool) mutant {
	return mutant{name, func(c *rtl.Cell) bool {
		return c.Mem != nil && len(c.Mem.Writes) > 0 &&
			f(&c.Mem.Writes[0])
	}}
}

func flip(c rtl.Const) rtl.Const {
	return rtl.Const(strings.NewReplacer("0", "1", "1", "0").
		Replace(string(c)))
}

var mutants = []mutant{
	kind(rtl.Add, rtl.Sub),
	kind(rtl.And, rtl.Or),
	kind(rtl.Lt, rtl.Le),
	kind(rtl.Div, rtl.Mod),
	kind(rtl.Shr, rtl.Sshr),
	{"mux arms", func(c *rtl.Cell) bool {
		c.A, c.B = c.B, c.A
		return c.Kind == rtl.Mux
	}},
	reg("clock edge", func(r *rtl.Reg) bool {
		r.ClockNeg = !r.ClockNeg
		return true
	}),
	reg("no enable", func(r *rtl.Reg) bool {
		ok := len(r.En) > 0
		r.En = nil
		r.EnGatesReset = false
		return ok
	}),
	reg("enable gates reset", func(r *rtl.Reg) bool {
		r.EnGatesReset = !r.EnGatesReset
		return len(r.En) > 0 && r.Reset == rtl.ResetSync
	}),
	reg("reset value", func(r *rtl.Reg) bool {
		r.Value = flip(r.Value)
		return r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetSync
	}),
	reg("reset level", func(r *rtl.Reg) bool {
		r.RstLow = !r.RstLow
		return r.Reset != rtl.ResetNone
	}),
	reg("asynchronous to synchronous", func(r *rtl.Reg) bool {
		ok := r.Reset == rtl.ResetAsync
		r.Reset = rtl.ResetSync
		return ok
	}),
	reg("power-up value", func(r *rtl.Reg) bool {
		r.Init = flip(r.Init)
		return r.Init != "" && r.InitFrom != rtl.InitNone
	}),
	read("collision", func(r *rtl.ReadPort) bool {
		for i, c := range r.Collide {
			if c == rtl.ReadOld {
				r.Collide[i] = rtl.ReadNew
			} else {
				r.Collide[i] = rtl.ReadOld
			}
		}
		return len(r.Collide) > 0
	}),
	read("read clock", func(r *rtl.ReadPort) bool {
		r.ClockNeg = !r.ClockNeg
		return len(r.Clock) > 0
	}),
	write("write enable", func(w *rtl.WritePort) bool {
		w.En = rtl.C(rtl.Fill(w.En.Width(), rtl.One))
		return true
	}),
	write("write clock", func(w *rtl.WritePort) bool {
		w.ClockNeg = !w.ClockNeg
		return true
	}),
	{"latch enable", func(c *rtl.Cell) bool {
		if c.Kind != rtl.Latch {
			return false
		}
		c.Reg.En = rtl.C("1")
		return true
	}},
}

// TestMutants proves that TestRandomDesigns can fail: the model of a
// changed design has to differ from the evaluator of the original.
func TestMutants(t *testing.T) {
	random := func(seed uint64) *rtl.Design {
		return rtltest.Random(seed/4, []rtltest.Config{
			{Defined: true, Mems: true, MaxWidth: 4},
			{Defined: true, Clocks: true, Mems: true, MaxWidth: 4},
			{Defined: true, Latches: true, Loops: true, MaxWidth: 4},
		}[seed%4-1])
	}
	for _, mu := range mutants {
		t.Run(mu.name, func(t *testing.T) {
			made, killed := 0, 0
			for seed := uint64(0); seed < 80 && killed < 3; seed++ {
				gold := memories(seed)
				if seed%4 > 0 {
					gold = random(seed)
				}
				text := rtl.Encode(gold)
				n := len(gold.Module(gold.Top).Cells)
				for i := 1; i < n && killed < 3; i++ {
					gate, err := rtl.Decode(text)
					if err != nil {
						t.Fatal(err)
					}
					cells := gate.Module(gate.Top).Cells
					if i >= len(cells) || !mu.do(&cells[i]) ||
						rtl.Validate(gate) != nil {
						continue
					}
					made++
					p, err := newPair(gold, gate, seed,
						model.Options{KeepInit: true})
					if err == nil {
						err = p.run(24)
					}
					if err != nil && !ignorable(err) {
						killed++
					}
				}
			}
			t.Logf("%d of %d differ", killed, made)
			if killed < 3 {
				t.Errorf("only %d of %d mutants differ", killed, made)
			}
		})
	}
}

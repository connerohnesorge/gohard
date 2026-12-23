package techmap_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

// A fault changes one primitive so that it does something else. It
// returns false if the cell has nothing to change.
type fault struct {
	name string
	do   func(r *rtltest.Rand, n *rtl.Instance) bool
}

func isDFF(n *rtl.Instance) bool { return strings.HasPrefix(n.Of, "SB_DFF") }
func isRAM(n *rtl.Instance) bool { return strings.HasPrefix(n.Of, "SB_RAM") }

func written(n *rtl.Instance) bool {
	for _, c := range n.Conns {
		if c.Port == "WE" || c.Port == "WCLKE" {
			if v, ok := c.Sig.Const(); ok && v == "0" {
				return false
			}
		}
	}
	return true
}

func swapPins(n *rtl.Instance, a, b string) bool {
	i := slices.IndexFunc(n.Conns, func(c rtl.Conn) bool { return c.Port == a })
	j := slices.IndexFunc(n.Conns, func(c rtl.Conn) bool { return c.Port == b })
	if i < 0 || j < 0 || n.Conns[i].Sig.Same(n.Conns[j].Sig) {
		return false
	}
	n.Conns[i].Sig, n.Conns[j].Sig = n.Conns[j].Sig, n.Conns[i].Sig
	return true
}

func setPin(n *rtl.Instance, pin string, v rtl.Bit) bool {
	for i := range n.Conns {
		c := &n.Conns[i]
		s := rtl.C(rtl.Fill(c.Sig.Width(), v))
		if c.Port == pin && !c.Sig.Same(s) {
			c.Sig = s
			return true
		}
	}
	return false
}

var faults = []fault{
	{"lut table", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		if n.Of != "SB_LUT4" {
			return false
		}
		b := []byte(n.Params[0].Bits)
		for i := range b {
			b[i] ^= 1
		}
		n.Params[0].Bits = rtl.Const(b)
		return true
	}},
	{"lut pin", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return n.Of == "SB_LUT4" && setPin(n, "I3", rtl.Zero)
	}},
	{"carry", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return n.Of == "SB_CARRY" && setPin(n, "CI", rtl.One)
	}},
	{"dff edge", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		if !isDFF(n) {
			return false
		}
		if s, ok := strings.CutPrefix(n.Of, "SB_DFFN"); ok {
			n.Of = "SB_DFF" + s
		} else {
			n.Of = "SB_DFFN" + strings.TrimPrefix(n.Of, "SB_DFF")
		}
		return true
	}},
	{"dff enable", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return isDFF(n) && setPin(n, "E", rtl.One)
	}},
	{"dff reset", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return isDFF(n) &&
			(setPin(n, "R", rtl.Zero) || setPin(n, "S", rtl.Zero))
	}},
	{"ram write enable", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		// The mask alone can hold back a write.
		mask := isRAM(n) && setPin(n, "MASK", rtl.Zero)
		return isRAM(n) && written(n) && setPin(n, "WCLKE", rtl.One) ||
			mask
	}},
	{"ram read enable", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return isRAM(n) && setPin(n, "RCLKE", rtl.One)
	}},
	{"ram address", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return isRAM(n) && swapPins(n, "RADDR", "WADDR")
	}},
	{"ram mask", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		return isRAM(n) && n.Params[len(n.Params)-1].Bits.Slice(0, 2) ==
			"00" && setPin(n, "MASK", rtl.One)
	}},
	{"ram contents", func(_ *rtltest.Rand, n *rtl.Instance) bool {
		if !isRAM(n) || strings.IndexByte(string(n.Params[0].Bits), '1') < 0 {
			return false
		}
		n.Params[0].Bits = rtl.Fill(256, rtl.Zero)
		return true
	}},
}

// inject applies f to one cell of a copy of d, nil if there is none.
func inject(t *testing.T, d *rtl.Design, f fault, r *rtltest.Rand,
) *rtl.Design {
	t.Helper()
	d, err := rtl.Decode(rtl.Encode(d))
	if err != nil {
		t.Fatal(err)
	}
	m := d.Module(d.Top)
	n := len(m.Cells)
	from := r.Intn(n)
	for k := range 9 * n {
		at := (from + k) % n
		if k < 8*n {
			// Cells of a kind stand side by side: the next one after a
			// random place would mostly be the first of its kind.
			at = r.Intn(n)
		}
		x := m.Cells[at].Inst
		if x != nil && f.do(r, x) {
			if d.Module(x.Of) == nil {
				d.Modules = append(d.Modules, ice40.Primitive(x.Of))
			}
			return d
		}
	}
	return nil
}

// TestFaults: the comparison that the other tests rely on sees a wrong
// netlist. Some faults change nothing that the outputs show, so not
// every one can be caught.
func TestFaults(t *testing.T) {
	type tally struct{ caught, all int }
	got := make([]tally, len(faults))
	for seed := range uint64(120) {
		d := randomMemory(seed)
		if seed%2 == 0 {
			d = rtltest.Random(seed, rtltest.Config{
				Defined: true, Cells: 8,
			})
		}
		o := techmap.Eager(techmap.Options{})
		out, _, err := techmap.Map(d, o)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := same(d, out, seed, 150); err != nil {
			continue // a reference that oscillates
		}
		r := rtltest.NewRand(seed)
		for i, f := range faults {
			bad := inject(t, out, f, r)
			if bad == nil {
				continue
			}
			got[i].all++
			_, _, err := same(d, bad, seed, 150)
			switch {
			case err == nil:
			case strings.HasPrefix(err.Error(), "step "):
				got[i].caught++
			default:
				t.Errorf("%s: %v", f.name, err)
			}
		}
	}
	for i, f := range faults {
		t.Logf("%s: %d of %d caught", f.name, got[i].caught, got[i].all)
		if got[i].all < 10 || 5*got[i].caught < 2*got[i].all {
			t.Errorf("%s: too few are caught", f.name)
		}
	}
}

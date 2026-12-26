package ice40_test

import (
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40/icetest"
)

func read(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const recording = "../../../testdata/rtl/oracle/cells.txt"

// TestModels compares every model with what Icarus Verilog makes of
// Yosys's cells_sim.v (go run ./tools/oracle --update -design cells rtl).
func TestModels(t *testing.T) {
	rec, cases := read(t, recording), icetest.Cases()
	known, probs := icetest.Compare(rec, cases)
	if len(probs) > 0 {
		t.Error(strings.Join(probs, "\n"))
	}
	if known < 25000 {
		t.Errorf("only %d digits are known on both sides", known)
	}
	seen := map[string]bool{}
	for _, c := range cases {
		seen[c.Of] = true
	}
	for _, n := range ice40.Names() {
		if !seen[n] {
			t.Errorf("%s has no case", n)
		}
	}
}

// TestModelFaults: a cell with another parameter does not pass, so that
// the comparison above says something.
func TestModelFaults(t *testing.T) {
	rec := read(t, recording)
	caught, all := map[string]int{}, map[string]int{}
	cases := icetest.Cases()
	for i, c := range cases {
		if c.Of == "SB_MAC16" && i%4 != 0 {
			continue // the others tell no more
		}
		for k, p := range c.Params {
			if strings.HasPrefix(p.Name, "INIT_") && p.Name != "INIT_0" {
				continue // the addresses stay small
			}
			c.Params = slices.Clone(cases[i].Params)
			b := []byte(p.Bits)
			for j := range b {
				b[j] ^= 1
				if len(b) == 32 && j < 30 {
					b[j] = '0'
				}
			}
			c.Params[k].Bits = rtl.Const(b)
			all[p.Name]++
			if _, probs := icetest.Compare(rec, []icetest.Case{c}); len(
				probs) > 0 {
				caught[p.Name]++
			}
		}
	}
	for n, k := range all {
		if caught[n] == 0 {
			t.Errorf("%s: none of %d faults is caught", n, k)
		}
	}
	if caught["LUT_INIT"] != all["LUT_INIT"] ||
		caught["INIT_0"] != all["INIT_0"] {
		t.Error("a fault of a table is not caught")
	}
}

func TestModelLimits(t *testing.T) {
	for _, n := range []rtl.Instance{
		{Of: "SB_IO"}, // PIN_TYPE 0 has a register
		{Of: "SB_LUT4", Params: []rtl.Param{
			{Name: "LUT_INIT", Kind: rtl.ParamText, Text: "x"},
		}},
		{Of: "SB_RAM40_4K", Params: []rtl.Param{
			{Name: "READ_MODE", Kind: rtl.ParamInt, Int: 7},
		}},
		{Of: "SB_MAC16", Params: []rtl.Param{
			{Name: "MODE_8x8", Kind: rtl.ParamInt, Int: 1},
			{Name: "PIPELINE_16x16_MULT_REG2", Kind: rtl.ParamInt, Int: 1},
		}},
	} {
		if m, err := ice40.Model(&n); err == nil {
			t.Errorf("%s: a model %v without an error", n.Of, m)
		}
	}
	if m, err := ice40.Model(&rtl.Instance{Of: "FOO"}); m != nil ||
		err != nil {
		t.Errorf("a model for an unknown cell: %v, %v", m, err)
	}
	if ice40.Primitive("FOO") != nil {
		t.Error("an unknown cell")
	}
}

func TestDFF(t *testing.T) {
	names := ice40.Names()
	seen := map[string]bool{}
	for i := range 4 {
		for _, k := range []rtl.ResetKind{
			rtl.ResetNone, rtl.ResetAsync, rtl.ResetSync,
		} {
			for _, v := range []bool{false, true} {
				n := ice40.DFF(i&1 != 0, i&2 != 0, k, v)
				if !slices.Contains(names, n) {
					t.Errorf("there is no %s", n)
				}
				seen[n] = true
			}
		}
	}
	if len(seen) != 20 {
		t.Errorf("%d kinds of registers, want 20", len(seen))
	}
}

// TestDelays: delays.txt is what tools/icetiming wrote.
func TestDelays(t *testing.T) {
	sum := fmt.Sprintf("%x  delays.txt\n",
		sha256.Sum256([]byte(read(t, "delays.txt"))))
	if want := read(t, "delays.sha256"); sum != want {
		t.Errorf("delays.txt has the hash %s, want %s", sum, want)
	}
	for _, d := range []string{"up5k", "hx1k"} {
		last := 1 << 30
		for i := range 4 {
			v, ok := ice40.Delay(d, "LogicCell40", fmt.Sprintf("in%d", i),
				"lcout")
			if !ok || v <= 0 || v > last {
				t.Errorf("%s: in%d takes %d ps after %d", d, i, v, last)
			}
			last = v
		}
		if v, ok := ice40.Setup(d, "SB_RAM40_4K", "WDATA",
			"posedge:WCLK"); !ok || v <= 0 {
			t.Errorf("%s: no setup time of WDATA", d)
		}
	}
	if _, ok := ice40.Delay("up5k", "LogicCell40", "in9", "lcout"); ok {
		t.Error("a delay of a pin that does not exist")
	}
}

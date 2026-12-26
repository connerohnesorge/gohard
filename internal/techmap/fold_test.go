package techmap_test

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// TestLateEnable: when an enable ends the longest path, the registers
// choose between the old and the new value in their data, if that is
// faster and no larger. Registers with another enable keep it.
func TestLateEnable(t *testing.T) {
	d := design(t, "blinky_fsm")
	for _, dev := range []techmap.Device{techmap.UP5K, techmap.HX1K} {
		o := techmap.Options{Device: dev}
		_, before, err := techmap.Map(d, techmap.Enabled(o))
		if err != nil {
			t.Fatal(err)
		}
		out, after, err := techmap.Map(d, o)
		if err != nil {
			t.Fatal(err)
		}
		if after.Timing.Period >= before.Timing.Period ||
			after.Timing.Depth != 2 || before.Timing.Depth != 3 ||
			after.LUTs > before.LUTs || after.FFs != before.FFs {
			t.Errorf("%s: before %+v, after %+v", dev, before, after)
		}
		with, without := 0, 0
		for _, c := range after.Cells {
			switch {
			case !strings.HasPrefix(c.Name, "SB_DFF"):
			case strings.HasPrefix(c.Name, "SB_DFFE"):
				with += c.Count
			default:
				without += c.Count
			}
		}
		if with != 4 || without != 2 {
			t.Errorf("%s: %d registers with an enable, %d without", dev,
				with, without)
		}
		if _, unknown, err := same(d, out, 1, 2000); err != nil ||
			unknown > 0 {
			t.Errorf("%s: %d unknown, %v", dev, unknown, err)
		}
	}
}

// TestFolded: without any enable the only ones left are those a gated
// reset needs, and the netlist does the same.
func TestFolded(t *testing.T) {
	d := design(t, "blinky_fsm")
	out, rep, err := techmap.Map(d, techmap.Folded(techmap.Options{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range rep.Cells {
		if strings.HasPrefix(c.Name, "SB_DFFE") {
			t.Errorf("%d of %s", c.Count, c.Name)
		}
	}
	if _, _, err := same(d, out, 2, 2000); err != nil {
		t.Error(err)
	}
}

// TestFoldLimit: a design that the limit allows is mapped, also when a
// netlist tried for a late enable has too many gates.
func TestFoldLimit(t *testing.T) {
	d := design(t, "blinky_fsm")
	fit := 0
	for limit := 8; limit < 52; limit += 2 { // 44 and 46 stop a trial
		_, _, before := techmap.Map(d, techmap.Enabled(
			techmap.Options{Limit: limit}))
		_, _, after := techmap.Map(d, techmap.Options{Limit: limit})
		if (before == nil) != (after == nil) {
			t.Errorf("limit %d: %v, but %v without trials", limit, after,
				before)
		}
		if after == nil {
			fit++
		}
	}
	if fit == 0 || fit == 22 {
		t.Errorf("%d of 22 limits are enough", fit)
	}
}

// TestCarrySums: every sum of a chain of conditional additions stays in
// the LUT beside its carry. Paying for earlier inputs once broke them
// up, and the carries had to leave their chains: 152 LUTs in 176 cells.
func TestCarrySums(t *testing.T) {
	_, rep, err := techmap.Map(design(t, "lane"),
		techmap.Options{Device: techmap.HX8K})
	if err != nil {
		t.Fatal(err)
	}
	// Yosys 0.72 needs 124 LUTs.
	if rep.LUTs > 124 || rep.LogicCells > 146 || rep.Device.String() !=
		"hx8k" {
		t.Errorf("%s: %d LUTs, %d logic cells", rep.Device, rep.LUTs,
			rep.LogicCells)
	}
}

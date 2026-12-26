package synth_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// TestSliceDesigns runs the designs of the FPGA slice (#107) with 50
// seeds of 200 cycles: the IR never differs from the simulator.
func TestSliceDesigns(t *testing.T) {
	for _, name := range []string{"blinky_fsm", "bram", "carry", "macc"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var p project
			p.read(t, "", "testdata/fpga/"+name+"/"+name+".vhd")
			d, ds := synth.Elaborate(analyze(t, p), p.options(name))
			if d == nil {
				t.Fatal(ds)
			}
			equal := int64(0)
			for seed := range uint64(50) {
				a, err := agree(t, p, d, seed, 200, warmUp)
				if err == nil {
					err = a.Err()
				}
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				equal += int64(a.Counts[rtl.Equal])
			}
			if equal < 50*200 {
				t.Errorf("only %d values were defined in both", equal)
			}
		})
	}
}

package techmap_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// TestCorpus maps the example designs of the repository that exist as
// IR, for both devices.
func TestCorpus(t *testing.T) {
	var files []string
	for _, p := range []string{
		"testdata/*.rtl", "../rtl/testdata/*.rtl",
		"../rtl/testdata/semantics/*.rtl",
		"../../testdata/synth/*/gohard.ir",
	} {
		fs, err := filepath.Glob(p)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, fs...)
	}
	n, caught := 0, 0
	for _, f := range files {
		name := filepath.ToSlash(f)
		if strings.HasSuffix(name, "neorv32_cpu.rtl") {
			continue // TestNEORV32
		}
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		d, err := rtl.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		if _, _, err := rtltest.Refines(d, d, 1, 100); err != nil {
			t.Logf("%s: skipped: %v", name, err)
			continue
		}
		for _, o := range []techmap.Options{
			{DSP: true}, {Device: techmap.HX1K},
		} {
			out, rep, err := techmap.Map(d, o)
			if err != nil && strings.Contains(err.Error(),
				"write ports with different clocks") {
				continue // the device has nothing like it
			}
			if err != nil {
				t.Errorf("%s: %v", name, err)
				continue
			}
			_, unknown, err := same(d, out, 1, 300)
			if err != nil {
				t.Errorf("%s: %v", name, err)
			}
			if unknown > 0 {
				t.Logf("%s: %d bits unknown", name, unknown)
			}
			if rep.Unsourced > 0 && sourced(d) {
				t.Errorf("%s: %d cells without a source", name,
					rep.Unsourced)
			}
			n++
			bad := inject(t, out, faults[0], rtltest.NewRand(1))
			if bad == nil {
				caught++ // no logic at all
			} else if _, _, err := same(d, bad, 1, 300); err != nil {
				caught++
			}
		}
	}
	t.Logf("%d netlists, a fault seen in %d", n, caught)
	if n < 14 || 4*caught < 3*n {
		t.Error("too few netlists, or faults seen")
	}
}

// sourced reports whether every cell has a source.
func sourced(d *rtl.Design) bool {
	for _, m := range d.Modules {
		for i := range m.Cells[1:] {
			if m.Kind == rtl.Logic && len(m.Cells[i+1].Srcs) == 0 {
				return false
			}
		}
	}
	return true
}

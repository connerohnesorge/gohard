package synthtest

import (
	"flag"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

var from = flag.Uint64("synthtest.from", 0, "the first seed")
var count = flag.Uint64("synthtest.n", 40, "the number of designs")

// TestSeeds replays the designs that once failed (testdata/seeds).
func TestSeeds(t *testing.T) {
	fs, err := filepath.Glob("../../../testdata/seeds/synth/*.vhd")
	if err != nil || len(fs) == 0 {
		t.Fatalf("no seeds: %v", err)
	}
	for _, f := range fs {
		t.Run(filepath.Base(f), func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			head := map[string]string{}
			for l := range strings.Lines(string(b)) {
				l, ok := strings.CutPrefix(l, "-- ")
				if !ok {
					break
				}
				if k, v, ok := strings.Cut(l, ": "); ok {
					head[k] = strings.TrimSpace(v)
				}
			}
			seed, err := strconv.ParseUint(head["seed"], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			_, _, got := Check(string(b), seed)
			switch want := head["want"]; {
			case want == "" && got != nil:
				t.Error(got)
			case want != "" && (got == nil ||
				!strings.Contains(got.Error(), want)):
				t.Errorf("%v, want %s", got, want)
			}
		})
	}
}

// TestDesigns takes random designs through every check without a tool.
func TestDesigns(t *testing.T) {
	for i := range *count {
		seed := *from + i
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			text := Design(seed)
			if _, _, f := Check(text, seed); f != nil {
				t.Errorf("%v\n%s", f, text)
			}
		})
	}
}

// TestDetects: a random design shows most faults that a pass could make
// in it, with the stimuli of Check.
func TestDetects(t *testing.T) {
	made, found := 0, 0
	for seed := uint64(1); seed < 30; seed++ {
		text := Design(seed)
		gold, f := Lower(text)
		if f != nil {
			t.Fatal(f)
		}
		for _, x := range [][2]rtl.Kind{
			{rtl.Add, rtl.Sub}, {rtl.Lt, rtl.Ge}, {rtl.Eq, rtl.Ne},
		} {
			gate, _ := Lower(text)
			c := firstCell(gate, x[0])
			if c == nil {
				continue
			}
			c.Kind = x[1]
			made++
			var n Counts
			if n.Refines("fault", gold, gate, seed) != nil {
				found++
			}
		}
	}
	if made < 50 || found*2 < made {
		t.Errorf("%d of %d faults found", found, made)
	}
	t.Logf("%d of %d faults found", found, made)
}

func firstCell(d *rtl.Design, k rtl.Kind) *rtl.Cell {
	for i := range d.Module(d.Top).Cells {
		if c := &d.Module(d.Top).Cells[i]; c.Kind == k {
			return c
		}
	}
	return nil
}

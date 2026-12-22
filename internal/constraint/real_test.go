package constraint

import (
	"io/fs"
	"os"
	"path/filepath"
	"testing"
)

// TestRealFiles parses every constraint file of the project corpora:
// each reads back byte for byte and none has a syntax error, but for
// the known mistakes. docs/constraints.md lists the ones checked by
// hand.
func TestRealFiles(t *testing.T) {
	// [ get_ports KC705_FMC_HPC_SFP_SerialClock[3}]
	const broken = 7
	n, refused := 0, 0
	for _, dir := range []string{"grlib", "poc", "open-logic", "surf"} {
		root := filepath.Join("..", "..", "testdata", dir)
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry,
			err error,
		) error {
			if err != nil || d.IsDir() ||
				FormatOf(p) == FormatNone {
				return err
			}
			src, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			f := Parse(p, FormatOf(p), src)
			invariants(t, f)
			n++
			for _, q := range f.Problems {
				if q.Refused {
					refused++
					line, _ := f.Position(q.Start)
					if refused > broken {
						t.Errorf("%s:%d: %s", p, line, q.Message)
					}
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if n < 200 || refused != broken {
		t.Errorf("%d files, %d refused statements", n, refused)
	}
}

func TestPeriod(t *testing.T) {
	for _, c := range []struct {
		text, unit string
		ns         float64
	}{
		{"40", "", 40}, {"40ns", "", 40}, {"40.000 ns", "", 40},
		{"50 MHZ", "MHZ", 20}, {"4000ps", "ps", 4}, {"2us", "us", 2000},
		{"1ms", "ms", 1e6}, {"100 kHz", "kHz", 1e4}, {"1GHz", "GHz", 1},
		{"1e1", "", 10}, {"fast", "", 0}, {"40 V", "", 0}, {"-4", "", 0},
		{"0", "", 0}, {"", "", 0}, {"ns", "", 0},
	} {
		ns, unit, ok := period(c.text)
		if ns != c.ns || unit != c.unit || ok != (c.ns > 0) {
			t.Errorf("period(%q) = %v %q %v", c.text, ns, unit, ok)
		}
	}
}

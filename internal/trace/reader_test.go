package trace_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracetest"
)

// TestManifestPositions (#73): a lookup trusts the positions in the
// manifest to find its chunk, so a changed one is an error at once.
func TestManifestPositions(t *testing.T) {
	o := objects{}
	w := trace.NewStreamWriter(o.options(20, trace.Packed))
	replay(t, tracetest.Sample(), w)
	file, err := w.File()
	if err != nil {
		t.Fatal(err)
	}
	c := w.Chunks()[1]
	old := fmt.Sprintf("chunk %s %d %d %d ", c.Hash, c.Changes, c.Events,
		c.First)
	bad := strings.Replace(string(file), old, fmt.Sprintf(
		"chunk %s %d %d %d ", c.Hash, c.Changes, c.Events, c.First+1), 1)
	if bad == string(file) {
		t.Fatalf("no %q in the manifest", old)
	}
	if _, err := trace.NewReader([]byte(bad), o.get); err == nil {
		t.Error("a changed position is accepted")
	}
}

// TestReadTwice (#73): the sequences of a Reader start over each time,
// as those of a trace in memory do.
func TestReadTwice(t *testing.T) {
	r, err := trace.TraceReader(tracetest.Sample())
	if err != nil {
		t.Fatal(err)
	}
	steps, entries := r.Steps(), r.Entries()
	var n [2][2]int
	for i := range n {
		for range steps {
			n[i][0]++
		}
		for range entries {
			n[i][1]++
		}
	}
	if n[0] != n[1] || n[0][0] == 0 || n[0][1] == 0 {
		t.Errorf("first %v, then %v", n[0], n[1])
	}
}

// TestSignalLen: a range that does not fit is not a negative length, and
// a trace with such an array is refused.
func TestSignalLen(t *testing.T) {
	const lo, hi = math.MinInt64, math.MaxInt64
	for _, c := range []struct {
		left, right int64
		downto      bool
		want        int
	}{
		{0, 7, false, 8}, {7, 0, true, 8}, {7, 0, false, 0},
		{0, 7, true, 0}, {-1, -1, true, 1}, {0, hi, false, math.MaxInt},
		{lo, hi, false, math.MaxInt}, {hi, lo, true, math.MaxInt},
		{hi, lo, false, 0}, {lo, hi, true, 0},
	} {
		s := trace.Signal{Left: c.left, Right: c.right, Downto: c.downto}
		if n := s.Len(); n != c.want {
			t.Errorf("%+v: %d", c, n)
		}
	}
	for _, r := range []string{"0 to 9223372036854775807",
		"-9223372036854775808 to 9223372036854775807",
		"0 to 16777216"} {
		if _, err := trace.Decode([]byte("gohard-trace 1\n" +
			"testbench tb\nend 5\ntype i integer 0 5\n" +
			"type v array i\nsignal tb.b v signal " + r +
			"\n")); err == nil {
			t.Errorf("%s: accepted", r)
		}
	}
}

// TestUnobservedMemory (#73): a gap in a capture of a huge signal takes
// no memory for its elements, neither written nor read.
func TestUnobservedMemory(t *testing.T) {
	tr, err := trace.Decode([]byte("gohard-trace 2\ntestbench tb\n" +
		"end 10\nsource hardware\ninput capture c " +
		strings.Repeat("0", 64) + "\nstream 0 clk 5 0\n" +
		"type l logic\ntype v array l\n" +
		"signal tb.b v signal 0 to 16777200\n0 0 tb.b ~ -\n"))
	if err != nil {
		t.Fatal(err)
	}
	res := testing.Benchmark(func(b *testing.B) {
		b.Helper()

		b.ReportAllocs()
		for range b.N {
			r, err := trace.TraceReader(tr)
			if err != nil {
				b.Fatal(err)
			}
			v, _, ok, err := r.ValueAt("tb.b", 3)
			if v.Observed() || !ok || err != nil {
				b.Fatal(v, ok, err)
			}
		}
	})
	if n := res.AllocedBytesPerOp(); n == 0 || n > 16<<20 {
		t.Errorf("%d bytes allocated", n)
	}
}

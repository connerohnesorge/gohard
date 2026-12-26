package cli_test

import (
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

const longTrace = "/work/.gohard/traces/budget_hang_tb-0.trace"

// longSim holds budget_hang with a budget of 100 us: 70,005 changes, so
// two chunks.
func longSim(t *testing.T) *simenv.Sim {
	t.Helper()
	sim := simenv.New(simenv.Options{Dir: "/work"})
	files := map[string]string{"gohard.yaml": "simulation:\n" +
		"  time_budget: \"100 us\"\n"}
	for _, n := range []string{"budget_hang.vhd", "budget_hang_tb.vhd"} {
		b, err := os.ReadFile("../../testdata/corpus/budget_hang/" + n)
		if err != nil {
			t.Fatal(err)
		}
		files[n] = string(b)
	}
	for n, text := range files {
		if err := sim.FS.WriteFile("/work/"+n, []byte(text),
			0o644); err != nil {
			t.Fatal(err)
		}
	}
	return sim
}

func chunkNames(t *testing.T, fsys env.FS) []string {
	t.Helper()
	var out []string
	for n := range tree(t, fsys) {
		if _, h, ok := strings.Cut(n, "traces/objects/"); ok {
			out = append(out, h)
		}
		if strings.HasSuffix(n, ".part") {
			t.Errorf("%s stays", n)
		}
	}
	slices.Sort(out)
	return out
}

// TestLongTrace (#73): a long run is stored in chunks, which other
// seeds of it share; it exports, and without a chunk the export is
// trace/invalid and says what to do.
func TestLongTrace(t *testing.T) {
	sim := longSim(t)
	for _, seed := range []string{"0", "7"} {
		code, out, _ := fmtRun(sim, "check", "--sim", "--tb",
			"budget_hang_tb", "--seed", seed)
		if code != 1 || strings.Contains(out, "sim/race") {
			t.Fatalf("exit %d: %s", code, out)
		}
	}
	names := chunkNames(t, sim.FS)
	if len(names) != 2 {
		t.Fatalf("chunks %v", names)
	}
	tr, err := trace.Read(sim.FS, longTrace)
	if err != nil || len(tr.Changes) != 70005 {
		t.Fatalf("read back: %v", err)
	}
	for _, x := range []string{"vcd", "fst", "ghw"} {
		code, out, errs := fmtRun(sim, "trace", "export", "--format", x,
			".gohard/traces/budget_hang_tb-0.trace")
		if code != 0 || len(out) < 1000 {
			t.Errorf("%s: exit %d, %d bytes: %s", x, code, len(out),
				errs)
		}
	}
	if err := sim.FS.Remove("/work/.gohard/traces/objects/" +
		names[0]); err != nil {
		t.Fatal(err)
	}
	code, out, errs := fmtRun(sim, "trace", "export", "--format", "vcd",
		".gohard/traces/budget_hang_tb-0.trace")
	if code != 2 || !strings.Contains(out+errs, "trace/invalid") ||
		!strings.Contains(out+errs, "is missing") {
		t.Errorf("exit %d: %s%s", code, out, errs)
	}
	// The same run again stores the missing chunk.
	if code, _, _ := fmtRun(sim, "check", "--sim", "--tb",
		"budget_hang_tb"); code != 1 {
		t.Errorf("exit %d", code)
	}
	if got := chunkNames(t, sim.FS); !slices.Equal(got, names) {
		t.Errorf("chunks %v, want %v", got, names)
	}
}

// fullFS has no room for chunks after the first n.
type fullFS struct {
	env.FS
	n *int
}

func (f fullFS) WriteTemp(dir, prefix string, data []byte) (string,
	error,
) {
	if strings.HasSuffix(dir, trace.ObjectsDir) {
		if *f.n--; *f.n < 0 {
			return "", fs.ErrPermission
		}
	}
	return f.FS.WriteTemp(dir, prefix, data)
}

// TestTraceStoreFails: a chunk that cannot be stored is
// cli/output-failed, exit 2, and leaves no trace and no chunks.
func TestTraceStoreFails(t *testing.T) {
	for n := range 2 {
		sim := longSim(t)
		plain := sim.FS
		left := n
		e := sim.Env()
		e.FS = fullFS{plain, &left}
		code, out, errs := runEnv(e, "check", "--sim", "--tb",
			"budget_hang_tb")
		if code != 2 || !strings.Contains(out+errs,
			"cli/output-failed") {
			t.Errorf("%d chunks: exit %d: %s%s", n, code, out, errs)
		}
		if got := chunkNames(t, plain); len(got) != 0 {
			t.Errorf("%d chunks: %v stay", n, got)
		}
		if _, err := plain.Stat(longTrace); err == nil {
			t.Errorf("%d chunks: a trace file", n)
		}
	}
}

package cli_test

import (
	"context"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// stopFS calls stop once, right after the op of the n-th chunk ("temp"
// or "rename") or of the mark of the run ("mark"). When dead is set all
// calls fail from then on, as if the process was killed. after counts
// the calls since.
type stopFS struct {
	env.FS
	op      string
	n       int
	stop    func()
	dead    bool
	stopped bool
	after   int
}

func (s *stopFS) hit(op, name string) {
	mark := op == "mark" && strings.HasSuffix(name, ".part")
	chunk := strings.Contains(filepath.ToSlash(name), "/objects")
	if s.stopped || op != s.op || !mark && !chunk {
		return
	}
	if s.n--; s.n == 0 {
		s.stopped = true
		s.stop()
	}
}

func (s *stopFS) err() error {
	if s.stopped {
		if s.after++; s.dead {
			return fs.ErrClosed
		}
	}
	return nil
}

func (s *stopFS) WriteTemp(dir, prefix string, data []byte) (string,
	error,
) {
	if err := s.err(); err != nil {
		return "", err
	}
	name, err := s.FS.WriteTemp(dir, prefix, data)
	s.hit("temp", dir)
	return name, err
}

func (s *stopFS) Rename(from, to string) error {
	if err := s.err(); err != nil {
		return err
	}
	err := s.FS.Rename(from, to)
	s.hit("rename", to)
	return err
}

func (s *stopFS) WriteFile(name string, data []byte,
	perm fs.FileMode,
) error {
	if err := s.err(); err != nil {
		return err
	}
	err := s.FS.WriteFile(name, data, perm)
	s.hit("mark", name)
	return err
}

func (s *stopFS) Remove(name string) error {
	if err := s.err(); err != nil {
		return err
	}
	return s.FS.Remove(name)
}

func (s *stopFS) ReadFile(name string) ([]byte, error) {
	if err := s.err(); err != nil {
		return nil, err
	}
	return s.FS.ReadFile(name)
}

func (s *stopFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if err := s.err(); err != nil {
		return nil, err
	}
	return s.FS.ReadDir(name)
}

// stopLong runs the design of sim until s stops it with intr.
func stopLong(t *testing.T, sim *simenv.Sim, s *stopFS,
	intr env.InterruptError,
) int {
	t.Helper()
	ctx, cancel := context.WithCancelCause(context.Background())
	defer cancel(nil)
	e := sim.Env()
	s.FS, s.stop = sim.FS, func() { cancel(intr) }
	e.FS = s
	code := cli.Run(ctx, e, []string{"check", "--sim", "--tb",
		"budget_hang_tb"})
	if !s.stopped {
		t.Fatalf("%s %d never came", s.op, s.n)
	}
	return code
}

// changeDesign makes the next run of longSim store other chunks.
func changeDesign(t *testing.T, sim *simenv.Sim, from, to string) {
	t.Helper()
	const name = "/work/budget_hang.vhd"
	b, err := sim.FS.ReadFile(name)
	if err != nil || !strings.Contains(string(b), from) {
		t.Fatalf("no %q: %v", from, err)
	}
	if err := sim.FS.WriteFile(name, []byte(strings.ReplaceAll(
		string(b), from, to)), 0o644); err != nil {
		t.Fatal(err)
	}
}

// traceFiles is the files under .gohard/traces.
func traceFiles(t *testing.T, fsys env.FS) map[string]string {
	t.Helper()
	out := map[string]string{}
	for n, b := range tree(t, fsys) {
		if strings.Contains(n, ".gohard/traces/") {
			out[path.Clean(n)] = b
		}
	}
	return out
}

// TestStopLeavesNoChunks (#101): a run stopped by SIGINT or SIGTERM,
// while it stores a chunk or between two, removes the chunks and the
// mark it made with a few file accesses, and leaves the files of the
// trace recorded before byte for byte.
func TestStopLeavesNoChunks(t *testing.T) {
	for _, intr := range []env.InterruptError{env.SIGINT, env.SIGTERM} {
		for _, before := range []bool{false, true} {
			for _, at := range []stopFS{{op: "mark", n: 1},
				{op: "temp", n: 1}, {op: "rename", n: 1},
				{op: "temp", n: 2}, {op: "rename", n: 2}} {
				if intr == env.SIGTERM && at.op != "rename" {
					continue // the same code as for SIGINT
				}
				sim := longSim(t)
				if before {
					if code, _, errs := fmtRun(sim, "check", "--sim",
						"--tb", "budget_hang_tb"); code != 1 {
						t.Fatalf("exit %d: %s", code, errs)
					}
					changeDesign(t, sim, "q + 1", "q + 3")
				}
				want := traceFiles(t, sim.FS)
				if before != (len(want) > 0) {
					t.Fatalf("files %v", want)
				}
				if code := stopLong(t, sim, &at,
					intr); code != intr.Exit {
					t.Errorf("%s: exit %d", intr.Signal, code)
				}
				got := traceFiles(t, sim.FS)
				for n := range got {
					if _, ok := want[n]; !ok {
						t.Errorf("%s at %s: %s stays", intr.Signal,
							at.op, n)
					}
				}
				for n, b := range want {
					if got[n] != b {
						t.Errorf("%s at %s: %s changed", intr.Signal,
							at.op, n)
					}
				}
				if at.after > 30 {
					t.Errorf("%s at %s: %d file accesses after it",
						intr.Signal, at.op, at.after)
				}
			}
		}
	}
}

// TestKilledRun (#101): a killed run leaves its mark and its chunks. The
// trace before it stays whole; the next complete run of the testbench
// and seed removes the mark, but not the chunks, since it cannot tell
// them from those of a run in progress. One that is stopped before that
// leaves both alone too.
func TestKilledRun(t *testing.T) {
	sim := longSim(t)
	runOK := func() []string {
		t.Helper()
		if code, _, errs := fmtRun(sim, "check", "--sim", "--tb",
			"budget_hang_tb"); code != 1 {
			t.Fatalf("exit %d: %s", code, errs)
		}
		if _, err := trace.Read(sim.FS, longTrace); err != nil {
			t.Fatal(err)
		}
		return chunkNames(t, sim.FS)
	}
	old := runOK()
	changeDesign(t, sim, "q + 1", "q + 3")
	stopLong(t, sim, &stopFS{op: "rename", n: 1, dead: true},
		env.SIGINT)
	if _, err := trace.Read(sim.FS, longTrace); err != nil {
		t.Errorf("the old trace: %v", err)
	}
	left := traceFiles(t, sim.FS)
	if len(left) != len(old)+4 { // the trace, its repro, the mark, a chunk
		t.Fatalf("left %v, had %v", slices.Sorted(maps.Keys(left)),
			old)
	}
	changeDesign(t, sim, "q + 3", "q + 5")
	stopLong(t, sim, &stopFS{op: "rename", n: 1}, env.SIGINT)
	stopped := traceFiles(t, sim.FS)
	for n, b := range left {
		if !strings.HasSuffix(n, ".part") && stopped[n] != b {
			t.Errorf("%s changed", n)
		}
	}
	now := runOK() // fails on a mark that stays
	for _, h := range old {
		if slices.Contains(now, h) {
			t.Errorf("chunk %s of the replaced trace stays", h)
		}
	}
	for n := range left {
		_, h, ok := strings.Cut(n, "/objects/")
		if ok && !slices.Contains(old, h) && !slices.Contains(now, h) {
			t.Errorf("chunk %s of the killed run is gone", h)
		}
	}
	if again := runOK(); !slices.Equal(again, now) {
		t.Errorf("chunks %v, then %v", now, again)
	}
}

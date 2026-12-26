package impl_test

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/impl"
)

const placedPath = "/w/.gohard/impl/up5k/placed.json"

// incremental runs blinky from the recording: once as it was recorded,
// then after change with Incremental, with hook in the place of the
// nextpnr runs that get the programs. It returns the record and the
// nextpnr runs of the second build.
func incremental(t *testing.T, change func(env.Env, *impl.Options),
	hook func(c env.Command) (env.Result, error),
) (*impl.Record, [][]string) {
	t.Helper()
	e := world()
	played := recording(t, "blinky/golden/up5k.replay.gz").Executor(e.FS)
	e.Executor = played
	if rec, ds := impl.Run(context.Background(),
		blinky(t, e)); rec == nil {
		t.Fatal(ds)
	}
	var runs [][]string
	e.Executor = wrap{played, func(name string, c env.Command) (
		env.Result, error, bool,
	) {
		if name != "nextpnr-ice40" || len(c.Args) < 2 {
			return env.Result{}, nil, false
		}
		runs = append(runs, c.Args)
		i := slices.Index(c.Args, "--pre-place")
		if i < 0 {
			return env.Result{}, nil, false
		}
		r, err := hook(c)
		if err != nil || r.ExitCode != 0 {
			return r, err, true
		}
		// The recorded run stands for one with the programs.
		c.Args = slices.Delete(slices.Clone(c.Args), i, i+4)
		out, err := played.Run(context.Background(), c)
		out.Stdout = append(r.Stdout, out.Stdout...)
		return out, err, true
	}}
	o := blinky(t, e)
	o.Incremental = true
	if change != nil {
		change(e, &o)
	}
	rec, ds := impl.Run(context.Background(), o)
	if rec == nil {
		t.Fatal(ds)
	}
	return rec, runs
}

func TestIncremental(t *testing.T) {
	var base *impl.Record
	rec, runs := incremental(t, func(e env.Env, _ *impl.Options) {
		b, _ := e.FS.ReadFile(recordPath)
		base, _ = impl.Unmarshal(b)
	}, func(_ env.Command) (env.Result, error) {
		return env.Result{Stdout: []byte("gohard: kept 7 of 9 cells, 1 " +
			"pinned, 0.10 s\nInfo: x\ngohard: kept 20 of 31 arcs, 5 " +
			"nets whole, 1 in part, 0.20 s\n")}, nil
	})
	want := impl.Incremental{Base: base.PlacedSHA256, CellsKept: 7,
		Cells: 9, ArcsKept: 20, Arcs: 31}
	if *rec.Incremental != want {
		t.Errorf("got %+v", *rec.Incremental)
	}
	if len(runs) != 1 || strings.Join(runs[0][len(runs[0])-4:], " ") !=
		"--pre-place .gohard/impl/up5k/lock_place.py "+
			"--pre-route .gohard/impl/up5k/lock_route.py" {
		t.Errorf("ran %q", runs)
	}
	if i := slices.IndexFunc(rec.Commands, func(c []string) bool {
		return c[0] == "nextpnr-ice40"
	}); !slices.Contains(rec.Commands[i], "--pre-route") {
		t.Errorf("the record has the command %q", rec.Commands[i])
	}
	// The programs kept nothing: too much is new.
	rec, _ = incremental(t, nil, func(env.Command) (env.Result, error) {
		return env.Result{Stdout: []byte("gohard: kept 0 of 9 cells, 1 " +
			"pinned, 0.10 s\n")}, nil
	})
	if rec.Incremental.Full != "too much of the netlist changed" {
		t.Errorf("got %+v", *rec.Incremental)
	}
}

// TestIncrementalFallsBack: when nextpnr cannot go on from the old
// places, or there are none, the build is a full one, as if it had not
// been asked for, and the record says why.
func TestIncrementalFallsBack(t *testing.T) {
	never := func(env.Command) (env.Result, error) {
		t.Error("nextpnr got the programs")
		return env.Result{}, nil
	}
	fails := func(env.Command) (env.Result, error) {
		return env.Result{ExitCode: 1, Stderr: []byte(
			"ERROR: Failed to route arc 3 of net x\n")}, nil
	}
	remove := func(name string) func(env.Env, *impl.Options) {
		return func(e env.Env, _ *impl.Options) { _ = e.FS.Remove(name) }
	}
	edit := func(name, from, to string) func(env.Env, *impl.Options) {
		return func(e env.Env, _ *impl.Options) {
			b, err := e.FS.ReadFile(name)
			if err != nil || !bytes.Contains(b, []byte(from)) {
				t.Fatal(name, err)
			}
			_ = e.FS.WriteFile(name, bytes.Replace(b, []byte(from),
				[]byte(to), 1), 0o644)
		}
	}
	for _, c := range []struct {
		change func(env.Env, *impl.Options)
		hook   func(env.Command) (env.Result, error)
		full   string
		runs   int
	}{
		{nil, fails, "nextpnr-ice40: Failed to route arc 3 of net x", 2},
		{remove(recordPath), never, "there is no build before", 1},
		{remove(placedPath), never,
			"placed.json is not that of the build before", 1},
		{edit(placedPath, `"NEXTPNR_BEL": "X`, `"NEXTPNR_BEL": "Y`),
			never, "placed.json is not that of the build before", 1},
		{edit(recordPath, `"schema": 1`, `"schema": 2`), never,
			"the record of the build before cannot be read", 1},
		{edit(recordPath, `"device": "up5k"`, `"device": "up3k"`), never,
			"the build before is for ice40-up5k-sg48", 1},
		{edit(recordPath, `"frontend": "ghdl"`, `"frontend": "gohard"`),
			never, "the build before is of the front end gohard", 1},
	} {
		rec, runs := incremental(t, c.change, c.hook)
		if rec.Incremental.Full != c.full || len(runs) != c.runs ||
			slices.Contains(runs[len(runs)-1], "--pre-place") {
			t.Errorf("%s: got %+v after %d runs", c.full,
				*rec.Incremental, len(runs))
		}
		// But for that, it is the record of a build without the option.
		rec.Incremental = nil
		text, err := impl.Marshal(rec)
		if err != nil || !bytes.Equal(text, load(t,
			"blinky/golden/up5k.record.json")) {
			t.Errorf("%s: another record: %v", c.full, err)
		}
	}
}

// TestIncrementalSlower: a run that loses more than 5 % of the clock
// rate of the last full build is thrown away for a full one. Losses do
// not add up over builds: each names the rate of the full one.
func TestIncrementalSlower(t *testing.T) {
	keeps := func(env.Command) (env.Result, error) {
		return env.Result{Stdout: []byte("gohard: kept 7 of 9 cells, 1 " +
			"pinned, 0.10 s\n")}, nil
	}
	var now float64
	for _, c := range []struct {
		was, full float64 // of now; 0: not in the record
		slower    bool
	}{{1, 0, false}, {1.04, 0, false}, {1.06, 0, true}, {0.5, 0, false},
		{1.02, 1.04, false}, {1.02, 1.06, true}} {
		rec, runs := incremental(t, func(e env.Env, _ *impl.Options) {
			b, _ := e.FS.ReadFile(recordPath)
			r, err := impl.Unmarshal(b)
			if err != nil || len(r.Clocks) != 1 {
				t.Fatal(err)
			}
			now = r.Clocks[0].AchievedMHz
			r.Clocks[0].AchievedMHz = c.was * now
			r.Clocks[0].FullMHz = c.full * now
			b, _ = impl.Marshal(r)
			_ = e.FS.WriteFile(recordPath, b, 0o644)
		}, keeps)
		inc, full := rec.Incremental, rec.Clocks[0].FullMHz
		if c.slower {
			if len(runs) != 2 || slices.Contains(runs[1], "--pre-place") ||
				!strings.Contains(inc.Full, " would only reach ") ||
				inc.CellsKept != 0 || full != 0 {
				t.Errorf("%v: %d runs, %+v, %v", c, len(runs), *inc, full)
			}
			continue
		}
		if want := cmp.Or(c.full, c.was) * now; len(runs) != 1 ||
			inc.Full != "" || inc.CellsKept != 7 || full != want {
			t.Errorf("%v: %d runs, %+v, %v", c, len(runs), *inc, full)
		}
	}
}

// TestIncrementalTimeout: a run that took too long is not started over.
func TestIncrementalTimeout(t *testing.T) {
	e := world()
	played := recording(t, "blinky/golden/up5k.replay.gz").Executor(e.FS)
	e.Executor = played
	o := blinky(t, e)
	if rec, ds := impl.Run(context.Background(), o); rec == nil {
		t.Fatal(ds)
	}
	n := 0
	e.Executor = wrap{played, func(name string, c env.Command) (
		env.Result, error, bool,
	) {
		if name != "nextpnr-ice40" || len(c.Args) < 2 {
			return env.Result{}, nil, false
		}
		n++
		return env.Result{}, env.ErrTimeout, true
	}}
	o.Env, o.Incremental, o.Timeout = e, true, time.Minute
	rec, ds := impl.Run(context.Background(), o)
	if rec != nil || codes(ds) != "impl/timeout" || n != 1 {
		t.Errorf("%d runs, %v", n, ds)
	}
}

// TestIncrementalMisrouted: a run that nextpnr was happy with, but whose
// wires go through a cell, is thrown away for a full one.
func TestIncrementalMisrouted(t *testing.T) {
	e := world()
	played := recording(t, "blinky/golden/up5k.replay.gz").Executor(e.FS)
	e.Executor = played
	o := blinky(t, e)
	if rec, ds := impl.Run(context.Background(), o); rec == nil {
		t.Fatal(ds)
	}
	n := 0
	bel := regexp.MustCompile(`"NEXTPNR_BEL": "(X\d+/Y\d+)/lc(\d)"`)
	route := regexp.MustCompile(`"ROUTING": "[^"]+"`)
	e.Executor = wrap{played, func(name string, c env.Command) (
		env.Result, error, bool,
	) {
		i := slices.Index(c.Args, "--pre-place")
		if name != "nextpnr-ice40" || i < 0 {
			return env.Result{}, nil, false
		}
		n++
		c.Args = slices.Delete(slices.Clone(c.Args), i, i+4)
		out, err := played.Run(context.Background(), c)
		b, _ := e.FS.ReadFile(placedPath)
		m := bel.FindSubmatch(b)
		if m == nil {
			t.Fatal("no logic cell")
		}
		pip := fmt.Sprintf("%s/lutff_%s:in_3_lut.->.lutff_%s:out", m[1],
			m[2], m[2])
		_ = e.FS.WriteFile(placedPath, route.ReplaceAll(b, []byte(
			`"ROUTING": "w;`+pip+`;1"`)), 0o644)
		return out, err, true
	}}
	o.Env, o.Incremental = e, true
	rec, ds := impl.Run(context.Background(), o)
	if rec == nil {
		t.Fatal(ds)
	}
	if n != 1 || !strings.Contains(rec.Incremental.Full,
		" goes through the used LUT ") || slices.ContainsFunc(
		rec.Commands, func(c []string) bool {
			return slices.Contains(c, "--pre-place")
		}) {
		t.Errorf("%d runs, %+v", n, *rec.Incremental)
	}
}

// TestIncrementalSeed: another seed asks for another placement.
func TestIncrementalSeed(t *testing.T) {
	e := world()
	e.Executor = recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS)
	o := blinky(t, e)
	if rec, ds := impl.Run(context.Background(), o); rec == nil {
		t.Fatal(ds)
	}
	b, _ := e.FS.ReadFile(recordPath)
	_ = e.FS.WriteFile(recordPath, bytes.Replace(b, []byte(`"seed": 1`),
		[]byte(`"seed": 2`), 1), 0o644)
	o.Incremental = true
	rec, ds := impl.Run(context.Background(), o)
	if rec == nil || rec.Incremental.Full !=
		"the build before has another seed" {
		t.Errorf("%+v %v", rec, ds)
	}
}

// TestTwoRuns: while one run builds a target another is refused and
// leaves everything alone; afterwards nothing marks the folder.
func TestTwoRuns(t *testing.T) {
	e := world()
	played := recording(t, "blinky/golden/up5k.replay.gz").Executor(e.FS)
	var second []diag.Diagnostic
	var o impl.Options
	e.Executor = wrap{played, func(name string, c env.Command) (
		env.Result, error, bool,
	) {
		if name == "icepack" && len(c.Args) > 1 && second == nil {
			second = []diag.Diagnostic{}
			var rec *impl.Record
			if rec, second = impl.Run(context.Background(),
				o); rec != nil {
				t.Error("the second run has a record")
			}
		}
		return env.Result{}, nil, false
	}}
	o = blinky(t, e)
	rec, ds := impl.Run(context.Background(), o)
	if rec == nil {
		t.Fatal(ds)
	}
	if codes(second) != "cli/output-failed" || !strings.Contains(
		second[0].Message, "another gohard impl builds there") {
		t.Errorf("the second run: %v", second)
	}
	es, _ := e.FS.ReadDir("/w/.gohard/impl/up5k")
	for _, x := range es {
		if strings.HasPrefix(x.Name(), ".") {
			t.Errorf("%s is left", x.Name())
		}
	}
}

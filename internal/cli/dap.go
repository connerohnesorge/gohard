package cli

import (
	"cmp"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/dap"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/repro"
	"github.com/connerohnesorge/gohard/v2/internal/simdbg"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

func init() { lookup("dap").Run = runDAP }

// runDAP is `gohard dap` (#68): the simulation debugger over the Debug
// Adapter Protocol on stdio. It reads one frame at a time and writes
// the server's answers before it reads the next (internal/dap), so it
// needs no goroutine. It ends after a disconnect request or at the end
// of its input, with exit 0.
func runDAP(inv *Invocation) Result {
	if len(inv.Args) > 0 {
		return inv.usage("gohard dap takes no arguments")
	}
	srv := dap.New(dap.Options{Launch: func(a dap.LaunchArgs) (
		*dap.Launched, error,
	) {
		return dapLaunch(inv, a)
	}})
	fr := jsonrpc2.NewReader(inv.Env.Transport.Stdin, 0)
	for !srv.Done() {
		body, err := fr.ReadFrame()
		var skip *jsonrpc2.SkippedError
		switch {
		case errors.As(err, &skip):
			inv.Logf("dap: %s", err)
			continue
		case errors.Is(err, io.EOF):
			return Result{}
		case err != nil:
			inv.Logf("dap: %s", errReason(err))
			return Result{Exit: diag.ExitTool}
		}
		for _, m := range srv.Handle(body) {
			err := jsonrpc2.WriteFrame(inv.Env.Transport.Stdout, m)
			if err != nil {
				inv.Logf("dap: %s", errReason(err))
				return Result{Exit: diag.ExitTool}
			}
		}
	}
	return Result{}
}

// dapLaunch starts the session a launch request asks for: a run
// (dapRun), or a finished trace.
func dapLaunch(inv *Invocation, a dap.LaunchArgs) (*dap.Launched,
	error,
) {
	if a.Trace == "" {
		l, _, err := dapRun(inv, a)
		return l, err
	}
	shown := filepath.ToSlash(a.Trace)
	r, err := trace.Open(inv.Env.FS, a.Trace)
	if err != nil {
		return nil, errors.New("opening " + shown + ": " +
			errReason(err))
	}
	cwd, err := inv.Env.FS.Getwd()
	if err != nil {
		return nil, errors.New(errReason(err))
	}
	root, _ := config.FindRoot(inv.Env.FS, cwd)
	l := &dap.Launched{Root: root, Report: &diag.Report{},
		Testbench: r.Header().Testbench, Trace: shown}
	run := dap.LaunchArgs{Testbench: l.Testbench, Seed: a.Seed,
		Repro: a.Repro}
	if run.Repro == "" {
		// The repro file next to the trace says how it was run.
		n := strings.TrimSuffix(a.Trace, trace.Ext) + ".repro.json"
		if _, err := inv.Env.FS.Stat(n); err == nil {
			run.Repro = n
		}
	}
	l.Seed, l.NoRun = traceSeed(inv, run, r.Header())
	post, err := simdbg.Open(r, func() (*simdbg.Session, error) {
		if run.Repro == "" && r.Header().Source == trace.Replay {
			return nil, errors.New("the repro file of the replay, " +
				"which names what it replays, is not next to the trace")
		}
		x, s, err := dapRun(inv, run)
		if err != nil {
			return nil, err
		}
		// The run made this very trace, so its seed is known now.
		l.Fork, l.Seed, l.NoRun = x.Fork, x.Seed, false
		return s, nil
	})
	if err != nil {
		return nil, errors.New("opening " + shown + ": " +
			errReason(err))
	}
	l.Session = post
	return l, nil
}

// traceSeed is the seed of the finished trace that run simulates again,
// which its repro file or the launch says: a trace does not have it.
// noRun is true when neither does, or when no simulation made the trace.
func traceSeed(inv *Invocation, run dap.LaunchArgs, h trace.Header,
) (seed uint64, noRun bool) {
	if h.Source != trace.Sim && h.Source != trace.Replay {
		return 0, true
	}
	if run.Repro != "" {
		b, err := inv.Env.FS.ReadFile(run.Repro)
		if err != nil {
			return 0, true
		}
		r, err := repro.Unmarshal(b)
		return r.Seed, err != nil ||
			!strings.EqualFold(r.Testbench, h.Testbench)
	}
	if err := json.Unmarshal(run.Seed, &seed); err == nil {
		return seed, string(run.Seed) == "null"
	}
	var s string
	if json.Unmarshal(run.Seed, &s) != nil {
		return 0, true
	}
	seed, err := strconv.ParseUint(s, 10, 64)
	return seed, err != nil // "random" is no seed yet
}

// dapRun analyzes the project of the current directory as `gohard
// check --sim --tb TB --seed N` (or --repro FILE) does and starts the
// debug session of that run: the same analysis, configuration, std.env
// environment and run directory, so the session runs exactly what
// check --sim runs. The analysis must have no error.
func dapRun(inv *Invocation, a dap.LaunchArgs) (*dap.Launched,
	*simdbg.Session, error,
) {
	sub := *inv
	sub.Command = lookup("check")
	sub.Args = nil
	sub.values = map[string][]string{}
	if a.Repro != "" {
		sub.values["repro"] = []string{a.Repro}
	}
	var rep *diag.Report
	var in simInput
	sub.analyzed = func(r *diag.Report, i simInput) { rep, in = r, i }
	res := runCheck(&sub)
	if rep == nil {
		if res.Report == nil {
			return nil, nil, errors.New("the project could not be " +
				"analyzed")
		}
		return nil, nil, errors.New(string(diag.RenderText(res.Report)))
	}
	rep.Diagnostics = append(rep.Diagnostics, applyEnv(&sub, &in)...)
	if in.res == nil || failedReport(rep) {
		return nil, nil, errors.New("the design has errors:\n" +
			string(diag.RenderText(rep)))
	}
	seed, err := launchSeed(inv, a.Seed, in.cfg.Simulation.Seed)
	if err != nil {
		return nil, nil, err
	}
	want := a.Testbench
	if r := in.repro.header; r != nil {
		want, seed = r.Testbench, r.Seed
	}
	cands := simrun.Candidates(in.res, in.cfg.Simulation)
	var rds []diag.Diagnostic
	// The session reads the replayed trace again and again, and so must
	// not see it replaced.
	snap := env.NewSnapshot(inv.Env.FS)
	rd := sub
	rd.Env.FS = snap
	if in.replay, rds = loadReplay(&rd, in); len(rds) == 0 &&
		in.replay.src != nil {
		// Any entity can be the top of a replay (#100).
		want, rds = replayTop(&sub, in, in.replay)
		cands = []string{want}
	}
	if len(rds) > 0 {
		return nil, nil, errors.New(string(diag.RenderText(&diag.Report{
			Diagnostics: rds})))
	}
	if want == "" && len(cands) == 1 {
		want = cands[0]
	}
	tb, ok := findCandidate(cands, want)
	if !ok {
		list := strings.Join(cands, ", ")
		if list == "" {
			list = "none"
		}
		if want == "" {
			return nil, nil, errors.New("launch needs a testbench, " +
				"one of: " + list)
		}
		return nil, nil, errors.New(diag.New(diag.SimUnknownTestbench,
			want, list).Message)
	}
	h, err := header(&sub, in, tb, seed, false)
	if err != nil {
		return nil, nil, errors.New("hashing the sources: " +
			errReason(err))
	}
	o := simrun.Options{Result: in.res, Sim: in.cfg.Simulation,
		Testbench: tb, Seed: seed, Forces: forces(h),
		Replay: in.replay.src, Generics: in.replay.generics,
		Env: simrun.Env{ToolVersion: Version, Root: in.root,
			FS: snap, RunDir: repro.RunDir(h)},
		Cancelled: func() bool { return inv.Ctx.Err() != nil }}
	s := simdbg.StartBudget(o, in.cfg.Debug.CheckpointBytes)
	return &dap.Launched{Session: s, Root: in.root, Report: rep,
		Testbench: tb, Seed: seed,
		Fork: func(fs []simrun.Force) (dap.Forked, error) {
			return forkRun(&sub, in, o, h, fs)
		}}, s, nil
}

// forkRun runs the testbench of o again with more forces and
// writes the trace and the repro file of the fork, numbered after the
// last one there is (#74). It reads the inputs as the session read them
// (env.Snapshot). The files the design writes go to the
// fork's own run directory.
func forkRun(inv *Invocation, in simInput, o simrun.Options,
	h repro.Header, more []simrun.Force,
) (dap.Forked, error) {
	h.Forces = slices.Clone(h.Forces)
	for _, f := range more {
		h.Forces = append(h.Forces, repro.Force{
			Time: config.Time(f.At).String(), Delta: f.Delta,
			Signal: f.Signal, Value: f.Value})
	}
	slices.SortStableFunc(h.Forces, func(a, b repro.Force) int {
		s, _ := config.ParseTime(a.Time)
		t, _ := config.ParseTime(b.Time)
		return cmp.Or(cmp.Compare(s, t), cmp.Compare(a.Delta, b.Delta))
	})
	path := func(name string) string {
		return filepath.Join(in.root, filepath.FromSlash(name))
	}
	out := dap.Forked{Base: traceName(&h)}
	for h.Fork = 1; h.Fork < repro.MaxFork; h.Fork++ {
		// A fork with one of its files deleted still has its number.
		_, err := inv.Env.FS.Stat(path(traceName(&h)))
		_, err2 := inv.Env.FS.Stat(path(h.FileName()))
		if errors.Is(err, fs.ErrNotExist) &&
			errors.Is(err2, fs.ErrNotExist) {
			break
		}
	}
	o.Forces, o.Env.RunDir = forces(h), repro.RunDir(h)
	file := trace.NewFileWriter(inv.Env.FS, path(traceName(&h)),
		trace.StreamOptions{DumpScope: o.Sim.DumpScope})
	file.CleanOn(uncancelled(inv.Env.FS))
	defer file.Abort() // after a Commit it does nothing
	o.Stream = file.StreamWriter
	run := simrun.Run(o)
	if !run.Recorded || hasTool(run.Diagnostics) {
		return out, errors.New("the fork gave no trace:\n" + string(
			diag.RenderText(&diag.Report{Diagnostics: run.Diagnostics})))
	}
	if n := len(o.Forces) - run.Unforced; run.Unforced > 0 &&
		slices.Contains(more, o.Forces[n]) {
		return out, errors.New("the run ends before the fork's forces " +
			"take effect: fork it from an earlier stop")
	}
	h.Inputs = repro.InputFiles(run.Inputs)
	h.Listings = repro.InputFiles(run.Listings)
	ds := writeRun(inv, in, run, file, o.Env.RunDir, h, nil)
	if len(ds) > 0 {
		return out, errors.New(ds[0].Message)
	}
	out.Trace = traceName(&h)
	out.Repro = h.FileName()
	out.Status = run.Status.String() + " at " +
		config.Time(run.End).String()
	return out, nil
}

// failedReport reports an error or a tool failure: the run would not
// simulate.
func failedReport(r *diag.Report) bool {
	for _, d := range r.Diagnostics {
		if d.Severity == diag.Error || d.Class() == diag.Tool {
			return true
		}
	}
	return false
}

// launchSeed is the launch's seed: a number, a string as --seed takes
// it (random picks one through env.Rand and logs it), or def when
// absent.
func launchSeed(inv *Invocation, raw json.RawMessage, def uint64) (
	uint64, error,
) {
	if len(raw) == 0 || string(raw) == "null" {
		return def, nil
	}
	var n uint64
	if err := json.Unmarshal(raw, &n); err == nil {
		return n, nil
	}
	var s string
	if err := json.Unmarshal(raw, &s); err != nil {
		return 0, errors.New("seed must be an unsigned integer or " +
			"random, not " + string(raw))
	}
	seed, random, err := env.ParseSeed(s, inv.Env.Rand)
	if err != nil {
		return 0, errors.New("seed must be an unsigned integer or " +
			"random, not " + strconv.Quote(s))
	}
	if random {
		inv.Logf("%s", simrun.SeedText(seed))
	}
	return seed, nil
}

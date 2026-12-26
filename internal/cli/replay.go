package cli

import (
	"errors"
	"io/fs"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/replay"
	"github.com/connerohnesorge/gohard/v3/internal/repro"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/tracemap"
)

// replayFlags configure check --sim --replay (#100).
var replayFlags = []Flag{
	{
		Name: "replay", Kind: String, Value: "TRACE",
		Usage: "drive the inputs of the entity --tb from a recorded " +
			"trace",
	},
	{
		Name: "replay-gap", Kind: String, Value: "POLICY",
		Default: "fail", Enum: replay.GapNames(),
		Usage: "what to drive where the trace has no known value: " +
			strings.Join(replay.GapNames(), ", "),
	},
	{
		Name: "replay-map", Kind: String, Value: "FILE",
		Usage: "map file relating the names of the trace to the design",
	},
	{
		Name: "replay-setup", Kind: String, Value: "TIME",
		Usage: "time from new inputs to the clock edge of a sampled " +
			"trace (default half a period)",
	},
}

// replayInput is what a run replays: src for simrun and rec for the
// repro file; both nil without --replay.
type replayInput struct {
	src      *replay.Source
	rec      *repro.Replay
	generics []hier.Override
}

// loadReplay reads the trace and map of --replay, or those the repro
// file names, whose hashes were verified.
func loadReplay(inv *Invocation, in simInput) (replayInput,
	[]diag.Diagnostic,
) {
	var none replayInput
	usage := func(s string) (replayInput, []diag.Diagnostic) {
		return none, []diag.Diagnostic{newUsage(s)}
	}
	rec := &repro.Replay{}
	if h := in.repro.header; h != nil {
		for _, f := range []string{"replay", "replay-gap", "replay-map",
			"replay-setup", "generic"} {
			if inv.IsSet(f) {
				return usage("--" + f + " cannot be given with --repro, " +
					"which replays the recorded inputs")
			}
		}
		if h.Replay == nil {
			return none, nil
		}
		*rec = *h.Replay
	} else {
		if !inv.IsSet("replay") {
			for _, f := range []string{"replay-gap", "replay-map",
				"replay-setup"} {
				if inv.IsSet(f) {
					return usage("--" + f + " needs --replay")
				}
			}
			return none, nil
		}
		if inv.IsSet("generic") && (inv.Bool("synth") ||
			inv.Bool("formal") || inv.IsSet("top")) {
			other := "--synth"
			if inv.Bool("formal") {
				other = "--formal"
			}
			return usage("--generic sets a generic of the replayed " +
				"entity with --replay and of the --top unit without " +
				"it; run --replay and " + other + " separately")
		}
		rec.Gaps = inv.String("replay-gap")
		rec.Setup = inv.String("replay-setup")
		rec.Generics = inv.Strings("generic")
		path := func(flag string) (string, []diag.Diagnostic) {
			p, ok := projectPath(inv, in.root, inv.String(flag))
			if !ok {
				_, ds := usage("the file of --" + flag + " must be in " +
					"the project, so that the run can be reproduced")
				return "", ds
			}
			return p, nil
		}
		var ds []diag.Diagnostic
		if rec.Trace.Path, ds = path("replay"); ds != nil {
			return none, ds
		}
		if inv.IsSet("replay-map") {
			rec.Map = &repro.File{}
			if rec.Map.Path, ds = path("replay-map"); ds != nil {
				return none, ds
			}
		}
	}
	src := &replay.Source{Name: rec.Trace.Path, ToEnd: rec.ToEnd}
	var ok bool
	if src.Gaps, ok = replay.ParseGap(rec.Gaps); !ok {
		return usage("no gap policy " + strconv.Quote(rec.Gaps))
	}
	if rec.Setup != "" {
		t, ok := config.ParseTime(rec.Setup)
		if !ok || t <= 0 {
			return usage("--replay-setup must be a positive time such as " +
				"\"5 ns\", not " + strconv.Quote(rec.Setup))
		}
		src.Setup = trace.Time(t)
	}
	out := replayInput{src: src, rec: rec}
	for _, g := range rec.Generics {
		if !genericName.MatchString(g) {
			return usage("--generic must be NAME=VALUE, not " +
				strconv.Quote(g))
		}
		name, value, _ := strings.Cut(g, "=")
		out.generics = append(out.generics, hier.Override{Name: name,
			Value: value})
	}
	if ds := out.read(inv, in.root); ds != nil {
		return none, ds
	}
	return out, nil
}

// read opens the trace and the map and records their hashes.
func (r *replayInput) read(inv *Invocation, root string,
) []diag.Diagnostic {
	fsys := inv.Env.FS
	hash := func(f *repro.File) ([]byte, []diag.Diagnostic) {
		data, err := repro.ReadInput(fsys, filepath.Join(root,
			filepath.FromSlash(f.Path)))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, []diag.Diagnostic{diag.New(diag.CLIMissingPath,
				f.Path)}
		case err != nil:
			return nil, []diag.Diagnostic{diag.New(diag.SimReplayInvalid,
				f.Path, errReason(err))}
		}
		f.SHA256 = repro.Hash(data)
		return data, nil
	}
	if _, ds := hash(&r.rec.Trace); ds != nil {
		return ds
	}
	var err error
	r.src.Trace, err = trace.Open(fsys, filepath.Join(root,
		filepath.FromSlash(r.rec.Trace.Path)))
	if err != nil {
		return []diag.Diagnostic{diag.New(diag.TraceInvalid,
			r.rec.Trace.Path, strings.TrimPrefix(errReason(err),
				"trace: "))}
	}
	if r.rec.Map == nil {
		return nil
	}
	data, ds := hash(r.rec.Map)
	if ds != nil {
		return ds
	}
	m, err := tracemap.Parse(data)
	if err != nil {
		return []diag.Diagnostic{diag.New(diag.TraceMapInvalid,
			r.rec.Map.Path, err.Error())}
	}
	r.src.Map, r.src.MapName = m, r.rec.Map.Path
	r.src.MapSHA256 = r.rec.Map.SHA256
	return nil
}

// projectPath is the file arg of the command line as a slash path below
// root.
func projectPath(inv *Invocation, root, arg string) (string, bool) {
	cwd, err := inv.Env.FS.Getwd()
	if err != nil {
		return "", false
	}
	rel, err := filepath.Rel(root, env.Abs(cwd, arg))
	if err != nil {
		return "", false
	}
	rel = filepath.ToSlash(rel)
	return rel, rel != ".." && !strings.HasPrefix(rel, "../") &&
		!env.IsRooted(filepath.FromSlash(rel))
}

// replayTop is the top of a replay: --tb, or the test bench the trace
// names, which may be any entity of the project.
func replayTop(inv *Invocation, in simInput, r replayInput) (string,
	[]diag.Diagnostic,
) {
	want := r.src.Trace.Header().Testbench
	if h := in.repro.header; h != nil {
		want = h.Testbench
	} else if inv.IsSet("tb") {
		want = inv.String("tb")
	}
	var all []string
	for _, u := range in.res.Units {
		n := strings.ToLower(string(u.Name))
		if u.Kind == sema.UnitEntity && u.Decl != nil && !u.Duplicate &&
			!u.Opaque && !slices.Contains(all, n) {
			all = append(all, n)
		}
	}
	if tb, ok := findCandidate(all, want); ok {
		return tb, nil
	}
	return "", []diag.Diagnostic{diag.New(diag.SimUnknownTestbench, want,
		strings.Join(all, ", "))}
}

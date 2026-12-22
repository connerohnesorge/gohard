package impl

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
)

// Dir is the folder of the implementation results, relative to the
// project root, with one folder per target in it.
const Dir = ".gohard/impl"

// RecordFile is the name of the record in a target's folder. The flow
// removes it first and writes it last: a folder with a record has a
// complete result.
const RecordFile = "record.json"

// Options say what Run builds.
type Options struct {
	Env env.Env
	// Root is the absolute project root; the tools run there.
	Root string
	// Target names the folder below Dir. Letters, digits, "_", "." and
	// "-" only (ValidTarget).
	Target string
	// Gohard is the version for the record.
	Gohard   string
	Part     parts.Part
	Frontend Frontend
	// Constraints are .pcf, .lpf, .cst or .sdc files, as the family
	// wants them.
	Constraints []File
	// Config is gohard.yaml, for the record only: a build is stale when
	// it changed.
	Config []File
	// AllowUnconstrained lets nextpnr choose pins (iCE40 and ECP5).
	AllowUnconstrained bool
	Seed               int
	// Threads is for the passes of nextpnr that can use more than one;
	// 0 is 1. The placer and router chosen here do not depend on it.
	Threads int
	// FreqMHz, when positive, is the target frequency of clocks without
	// a constraint of their own.
	FreqMHz float64
	// Incremental starts place and route from the build that is in the
	// target folder (incremental.go).
	Incremental bool
	// Timeout bounds each program run.
	Timeout time.Duration
	// Top is the top-level entity.
	Top string
	// Signals place netlist names that carry no source location.
	Signals []Signal
	// Notes are the diagnostics of the front end for the record.
	Notes []diag.Diagnostic
	// Instances are the instances the cells are counted for.
	Instances []Instance
	// Log, when set, is told what runs.
	Log func(format string, args ...any)
}

// family is what differs between the FPGA families.
type family struct {
	synth  []string // Yosys command
	pnr    string
	pack   string
	routed string // what the packer reads
	bits   string // the bitstream
	pins   string // extension of the pin constraint file
}

var families = map[parts.Family]family{
	parts.ICE40: {synth: []string{"synth_ice40"},
		pnr: "nextpnr-ice40", pack: "icepack", routed: "design.asc",
		bits: "design.bin", pins: ".pcf"},
	parts.ECP5: {synth: []string{"synth_ecp5"}, pnr: "nextpnr-ecp5",
		pack: "ecppack", routed: "design.config", bits: "design.bit",
		pins: ".lpf"},
	parts.Gowin: {synth: []string{"synth_gowin"}, pnr: "nextpnr-himbaechel",
		pack: "gowin_pack", routed: "placed.json", bits: "design.fs",
		pins: ".cst"},
}

var validTarget = regexp.MustCompile(`^[A-Za-z0-9_-][A-Za-z0-9_.-]*$`)

// ValidTarget reports whether s can name a target.
func ValidTarget(s string) bool { return validTarget.MatchString(s) }

// flow is one Run.
type flow struct {
	Options
	fam      family
	dir      string // slash path below Root
	tools    map[string]string
	commands [][]string
	// fullMHz has the rate of each clock net in the last full build, for
	// an incremental run.
	fullMHz map[string]float64
}

// stop is a failure that is already a diagnostic.
type stop struct{ d diag.Diagnostic }

func (s stop) Error() string { return s.d.Message }

func fail(code diag.Code, args ...string) error {
	return stop{diag.New(code, args...)}
}

// Run builds the design and writes the record. It returns the record,
// or nil with at least one error, and the diagnostics. A clock that
// misses its constraint is an error, but the record is still written,
// so the critical path can be looked at. When ctx ends, Run returns
// nil and what it found so far.
func Run(ctx context.Context, o Options) (*Record, []diag.Diagnostic) {
	if o.Threads <= 0 {
		o.Threads = 1
	}
	if o.Log == nil {
		o.Log = func(string, ...any) {}
	}
	f := &flow{Options: o, fam: families[o.Part.Family],
		dir: Dir + "/" + o.Target, tools: map[string]string{}}
	rec, ds, err := f.run(ctx)
	var s stop
	switch {
	case ctx.Err() != nil:
		return nil, ds
	case errors.As(err, &s):
		return nil, append(ds, s.d)
	case err != nil:
		return nil, append(ds, diag.New(diag.CLIOutputFailed, f.dir,
			reason(err)))
	}
	return rec, ds
}

func (f *flow) run(ctx context.Context) (*Record, []diag.Diagnostic,
	error,
) {
	if f.fam.pnr == "" || !ValidTarget(f.Target) {
		return nil, nil, fail(diag.CLIUsage, fmt.Sprintf(
			"cannot build target %q for part %q", f.Target,
			f.Part.Name))
	}
	pins, err := f.constraints()
	if err != nil {
		return nil, nil, err
	}
	plan, err := f.Frontend.Plan(f.dir)
	if err != nil {
		return nil, nil, fail(diag.CLIUsage, err.Error())
	}
	rec := &Record{Schema: Schema, Gohard: f.Gohard, Target: f.Target,
		Top: f.Top, Generics: append([]string{}, plan.Generics...),
		Part: Describe(f.Part), Frontend: f.Frontend.Name(), Seed: f.Seed,
		Threads: f.Threads, Inputs: []Input{}}
	for _, in := range slices.Concat(plan.Inputs, f.Constraints,
		f.Config) {
		rec.Inputs = append(rec.Inputs, NewInput(in))
	}
	if err := f.mappedTop(plan); err != nil {
		return nil, nil, err
	}
	var ds []diag.Diagnostic
	rec.Tools, ds, err = f.findTools(ctx, plan)
	if err != nil {
		return nil, ds, err
	}
	release, err := f.claim()
	if err != nil {
		return nil, ds, err
	}
	defer release()
	var lock []byte
	if f.Incremental {
		var why string
		lock, rec.Incremental, why = f.base()
		if why != "" {
			rec.Incremental = &Incremental{Full: why}
		}
	}
	if err := f.prepare(plan); err != nil {
		return nil, ds, err
	}
	for _, s := range plan.Steps {
		if _, err := f.step(ctx, s); err != nil {
			return nil, ds, err
		}
	}
	netlist := f.dir + "/netlist.json"
	if plan.Mapped == nil {
		s, err := f.synthesis(plan, netlist)
		if err != nil {
			return nil, ds, err
		}
		if _, err := f.step(ctx, s); err != nil {
			return nil, ds, err
		}
	}
	res, err := f.implement(ctx, f.place(netlist, pins), lock, rec)
	if err != nil {
		return nil, ds, err
	}
	ds = append(ds, f.warnings(res)...)
	if _, err := f.step(ctx, f.packer()); err != nil {
		return nil, ds, err
	}
	rec.Commands = f.commands
	late, err := f.finish(rec, netlist)
	return rec, append(ds, late...), err
}

// constraints checks the constraint files against the family and
// returns the pin constraint file. nextpnr-ice40 and nextpnr-ecp5 place
// every pin where they like, with at most a warning, when there is no
// such file, so its absence is an error here.
func (f *flow) constraints() (string, error) {
	seen := map[string]string{}
	for _, c := range f.Constraints {
		ext := strings.ToLower(path.Ext(c.Path))
		if ext != f.fam.pins && ext != ".sdc" {
			return "", fail(diag.CLIUsage, fmt.Sprintf(
				"%s: %s parts take %s and .sdc constraint files",
				c.Path, familyName(f.Part.Family), f.fam.pins))
		}
		if seen[ext] != "" {
			return "", fail(diag.CLIUsage, fmt.Sprintf(
				"%s and %s: only one %s file can be used",
				seen[ext], c.Path, ext))
		}
		seen[ext] = c.Path
	}
	if seen[f.fam.pins] == "" &&
		(!f.AllowUnconstrained || f.Part.Family == parts.Gowin) {
		return "", fail(diag.ImplUnconstrained, f.fam.pins, f.Top)
	}
	return seen[f.fam.pins], nil
}

// mappedTop checks that a mapped netlist is of the top the record will
// name: nextpnr takes the netlist's own top and is not told another. A
// netlist that cannot be read is nextpnr's to reject.
func (f *flow) mappedTop(plan Plan) error {
	if plan.Mapped == nil || f.Top == "" {
		return nil
	}
	n, err := parseNetlist(plan.Mapped)
	if err != nil || n.name == f.Top {
		return nil //nolint:nilerr // nextpnr's to reject
	}
	return fail(diag.CLIUsage, fmt.Sprintf(
		"the top module of the netlist is %q, not %q", n.name, f.Top))
}

// findTools looks every program up before anything runs, and records
// their versions.
func (f *flow) findTools(ctx context.Context, plan Plan) ([]Tool,
	[]diag.Diagnostic, error,
) {
	var names []string
	for _, s := range plan.Steps {
		names = append(names, s.Tool)
	}
	if plan.Mapped == nil {
		names = append(names, "yosys")
	}
	names = append(names, f.fam.pnr, f.fam.pack)
	slices.Sort(names)
	names = slices.Compact(names)
	for _, n := range names {
		file, err := f.Env.Executor.LookPath(n)
		if err != nil {
			return nil, nil, fail(diag.ImplToolMissing, n,
				strings.Join(names, ", "), familyName(f.Part.Family))
		}
		f.tools[n] = file
	}
	var tools []Tool
	add := func(n, v string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fail(diag.ImplToolFailed, n,
				"its version cannot be read: "+reason(err),
				"no file; it did not start")
		}
		tools = append(tools, Tool{Name: n, Version: v})
		return nil
	}
	for _, n := range names {
		v, err := identify(ctx, f.Env, n, f.tools[n], f.Timeout)
		if err := add(n, v, err); err != nil {
			return nil, nil, err
		}
	}
	if slices.Contains(plan.Plugins, "ghdl") {
		v, err := pluginVersion(f.Env, f.tools["yosys"])
		if err := add("ghdl-plugin", v, err); err != nil {
			return nil, nil, err
		}
	}
	var ds []diag.Diagnostic
	for _, t := range tools {
		if want := Pinned[t.Name]; t.Version != want {
			ds = append(ds, diag.New(diag.ImplToolVersion, t.Name,
				t.Version, want))
		}
	}
	return tools, ds, nil
}

// results are the files a run can leave in the target folder, of any
// family, since a target may be built for another part. The record goes
// first: what is left when a removal fails has none.
var results = []string{RecordFile, "design.v", "design.il",
	"netlist.json", "lock.txt", "lock_place.py", "lock_route.py",
	"placed.json", "report.json", "design.asc",
	"design.config", "design.bin", "design.bit", "design.fs",
	"ghdl.log", "yosys.log", "nextpnr.log", "pack.log"}

// prepare makes the target folder, removes the old results and writes
// the files the plan brings.
func (f *flow) prepare(plan Plan) error {
	fsys := f.Env.FS
	if err := fsys.MkdirAll(f.abs(f.dir), 0o755); err != nil {
		return err
	}
	for _, n := range results {
		err := fsys.Remove(f.abs(f.dir + "/" + n))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	for _, w := range plan.Write {
		if err := f.write(w.Path, w.Data); err != nil {
			return err
		}
	}
	if plan.Mapped != nil {
		return f.write(f.dir+"/netlist.json", plan.Mapped)
	}
	return nil
}

func (f *flow) synthesis(plan Plan, netlist string) (Step, error) {
	synth := slices.Clone(f.fam.synth)
	if f.Part.Family == parts.ICE40 {
		// The delay model ABC maps for; only the "u" devices have DSPs.
		switch f.Part.Device[0] {
		case 'u':
			synth = append(synth, "-device", "u", "-dsp")
		case 'l':
			synth = append(synth, "-device", "lp")
		}
	}
	if f.Top != "" {
		synth = append(synth, "-top", f.Top)
	}
	line, err := yosysCommand(append(synth, "-json", netlist)...)
	if err != nil {
		return Step{}, fail(diag.CLIUsage, err.Error())
	}
	args := []string{"-q", "-T"}
	for _, p := range plan.Plugins {
		args = append(args, "-m", p)
	}
	script := strings.Join(append(slices.Clone(plan.Load), line), "; ")
	return Step{Name: "yosys", Tool: "yosys",
		Args: append(args, "-p", script), Outputs: []string{netlist}}, nil
}

func (f *flow) place(netlist, pins string) Step {
	routed := f.dir + "/" + f.fam.routed
	placed, rep := f.dir+"/placed.json", f.dir+"/report.json"
	args := f.Part.NextpnrArgs()
	switch f.Part.Family {
	case parts.ICE40, parts.ECP5:
		out, allow := "--asc", "--pcf-allow-unconstrained"
		if f.Part.Family == parts.ECP5 {
			out, allow = "--textcfg", "--lpf-allow-unconstrained"
		}
		if pins != "" {
			args = append(args, "--"+f.fam.pins[1:], pins)
		}
		if f.AllowUnconstrained {
			args = append(args, allow)
		}
		args = append(args, out, routed)
	case parts.Gowin:
		args = append(args, "--vopt", "cst="+pins)
	}
	for _, c := range f.Constraints {
		if strings.EqualFold(path.Ext(c.Path), ".sdc") {
			args = append(args, "--sdc", c.Path)
		}
	}
	args = append(args, "--json", netlist, "--write", placed,
		"--report", rep, "--detailed-timing-report",
		"--seed", strconv.Itoa(f.Seed),
		"--threads", strconv.Itoa(f.Threads), "--timing-allow-fail")
	if f.FreqMHz > 0 {
		args = append(args, "--freq",
			strconv.FormatFloat(f.FreqMHz, 'f', -1, 64))
	}
	s := Step{Name: "nextpnr", Tool: f.fam.pnr, Args: args,
		Outputs: []string{placed, rep}}
	if routed != placed {
		s.Outputs = append(s.Outputs, routed)
	}
	return s
}

// implement runs nextpnr, from the build before if there is a lock, and
// once more without one if that fails or makes the design slower: a
// change can leave no way, or only a long one, to place and to route the
// rest.
func (f *flow) implement(ctx context.Context, s Step, lock []byte,
	rec *Record,
) (env.Result, error) {
	if lock != nil {
		opts, err := f.lock(lock)
		if err != nil {
			return env.Result{}, err
		}
		locked := s
		locked.Args = append(slices.Clone(s.Args), opts...)
		n := len(f.commands)
		res, err := f.step(ctx, locked)
		msg, ok := failure(err)
		if err == nil {
			if msg, err = f.misrouted(); err != nil {
				return res, err
			}
			if msg == "" {
				inc := *rec.Incremental
				inc.kept(append(slices.Clone(res.Stdout),
					res.Stderr...))
				// A run that kept nothing was a full one.
				if inc.Full == "" {
					if msg, err = f.slower(); err != nil {
						return res, err
					}
				}
				if msg == "" {
					*rec.Incremental = inc
					return res, nil
				}
			}
		} else if !ok {
			return res, err
		}
		f.Log("no incremental build, running in full: %s", msg)
		rec.Incremental.Full = msg
		f.commands = f.commands[:n]
	}
	return f.step(ctx, s)
}

func (f *flow) packer() Step {
	routed, bits := f.dir+"/"+f.fam.routed, f.dir+"/"+f.fam.bits
	s := Step{Name: "pack", Tool: f.fam.pack,
		Args: []string{routed, bits}, Outputs: []string{bits}}
	if f.Part.Family == parts.Gowin {
		s.Args = []string{"-d", f.Part.Device, "-o", bits, routed}
	}
	return s
}

// step runs one program, keeps its output in <name>.log and checks that
// it wrote its files.
func (f *flow) step(ctx context.Context, s Step) (env.Result, error) {
	f.commands = append(f.commands, append([]string{s.Tool}, s.Args...))
	f.Log("%s %s", s.Tool, strings.Join(s.Args, " "))
	log := f.dir + "/" + s.Name + ".log"
	for _, out := range s.Outputs {
		// An output left from another run must not pass for this one's.
		err := f.Env.FS.Remove(f.abs(out))
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return env.Result{}, err
		}
	}
	res, err := f.Env.Executor.Run(ctx, env.Command{
		Path: f.tools[s.Tool], Args: s.Args, Dir: f.Root,
		Timeout: f.Timeout,
	})
	if ctx.Err() != nil {
		return res, ctx.Err()
	}
	text := slices.Clone(res.Stderr)
	if s.Stdout == "" {
		text = append(slices.Clone(res.Stdout), text...)
	}
	if werr := f.write(log, NormalizeLog(text)); werr != nil {
		return res, werr
	}
	switch {
	case errors.Is(err, env.ErrTimeout):
		return res, fail(diag.ImplTimeout, s.Tool, f.Timeout.String(),
			log)
	case err != nil:
		return res, fail(diag.ImplToolFailed, s.Tool, reason(err), log)
	case res.ExitCode != 0:
		return res, f.classify(s.Tool, res, log)
	}
	if s.Stdout != "" {
		if err := f.write(s.Stdout, res.Stdout); err != nil {
			return res, err
		}
	}
	for _, out := range s.Outputs {
		if _, err := f.Env.FS.Lstat(f.abs(out)); err != nil {
			return res, fail(diag.ImplToolFailed, s.Tool,
				"it did not write "+out, log)
		}
	}
	return res, nil
}

var (
	// crash marks the output of a program that failed by itself, not
	// because of the design: an abort or assertion in Yosys or nextpnr,
	// an uncaught C++ exception, an Ada exception in GHDL, a Python
	// traceback, ABC failing below Yosys.
	crash = regexp.MustCompile(`(?m)^(?:ERROR: Abort in |` +
		`ERROR: Assert |ERROR: ABC: execution of |.*Assertion failure: |terminate called |` +
		`raised [A-Z_.]+ : |.*GHDL Bug occurred|` +
		`Traceback \(most recent call last\)|.*[Ii]nternal error)`)
	ghdlError = regexp.MustCompile(
		`(?m)^(.+?):([0-9]+):([0-9]+):error: (.+)$`)
	// GHDL starts an error without a position with its own path.
	toolError = regexp.MustCompile(`(?m)^(?:ERROR: |` +
		`(?:.*[/\\])?ghdl(?:\.exe)?:error: |[Ee]rror: )(.+)$`)
)

// classify turns a failed run into a diagnostic: impl/rejected when the
// program says what is wrong with the design, at GHDL's position if it
// gives one, else impl/tool-failed.
func (f *flow) classify(tool string, res env.Result, log string) error {
	text := append(slices.Clone(res.Stderr), res.Stdout...)
	if m := crash.FindIndex(text); m != nil {
		line, _, _ := strings.Cut(string(text[m[0]:]), "\n")
		if strings.HasPrefix(line, "Traceback") {
			line = lastLine(text[m[0]:])
		}
		return fail(diag.ImplToolFailed, tool, clip(line), log)
	}
	if m := ghdlError.FindSubmatch(text); m != nil {
		line, col, _ := lineCol(string(m[2]) + "." + string(m[3]))
		return stop{diag.New(diag.ImplRejected, "ghdl",
			clip(string(m[4]))).At(string(m[1]), line, col)}
	}
	if m := toolError.FindSubmatch(text); m != nil {
		return fail(diag.ImplRejected, tool, clip(string(m[1])))
	}
	why := "exit status " + strconv.Itoa(res.ExitCode)
	if last := lastLine(res.Stderr); last != "" {
		why += ": " + clip(last)
	}
	return fail(diag.ImplToolFailed, tool, why, log)
}

func lastLine(b []byte) string {
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// clip keeps a tool's message to one short, printable line; the log has
// the rest.
func clip(s string) string {
	s = strings.TrimSpace(string(NormalizeLog([]byte(s))))
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return ' '
		}
		return r
	}, strings.ToValidUTF8(s, "?"))
	if r := []rune(s); len(r) > 300 {
		s = string(r[:300]) + "..."
	}
	return strings.TrimSuffix(s, ".")
}

var toolWarning = regexp.MustCompile(`(?m)^Warning: (.+)$`)

// warnings are what nextpnr warned about, without the timing failures,
// which finish reports itself.
func (f *flow) warnings(res env.Result) []diag.Diagnostic {
	var ds []diag.Diagnostic
	for _, m := range toolWarning.FindAllSubmatch(
		append(slices.Clone(res.Stderr), res.Stdout...), -1) {
		msg := clip(string(m[1]))
		if strings.HasPrefix(msg, "Max frequency for clock") {
			continue
		}
		ds = append(ds, diag.New(diag.ImplToolWarning, f.fam.pnr, msg))
	}
	return ds
}

// finish reads the results into rec and writes it.
func (f *flow) finish(rec *Record, netlist string) ([]diag.Diagnostic,
	error,
) {
	log := f.dir + "/nextpnr.log"
	bad := func(tool, name string, err error) error {
		return fail(diag.ImplToolFailed, tool, fmt.Sprintf(
			"%s cannot be read: %s", name, clip(err.Error())), log)
	}
	mapped, err := f.read(netlist)
	if err != nil {
		return nil, err
	}
	nl, err := parseNetlist(mapped)
	if err != nil {
		return nil, bad("yosys", netlist, err)
	}
	placed, err := f.read(f.dir + "/placed.json")
	if err != nil {
		return nil, err
	}
	rec.PlacementSHA256, err = placementDigest(placed)
	if err != nil {
		return nil, bad(f.fam.pnr, f.dir+"/placed.json", err)
	}
	text, err := f.read(f.dir + "/report.json")
	if err != nil {
		return nil, err
	}
	rep, err := parseReport(text)
	if err != nil {
		return nil, bad(f.fam.pnr, f.dir+"/report.json", err)
	}
	bits, err := f.read(f.dir + "/" + f.fam.bits)
	if err != nil {
		return nil, err
	}
	if rec.Top == "" {
		rec.Top = nl.name
	}
	rec.Bitstream = Output{Path: f.fam.bits, Size: len(bits),
		SHA256: hash(bits)}
	rec.NetlistSHA256 = hash(Normalize(mapped))
	rec.PlacedSHA256 = hash(Normalize(placed))
	rec.ReportSHA256 = hash(Normalize(text))
	loc := newLocator(nl, rec.Inputs, f.Signals)
	rec.Ports, rec.Cells = nl.ports(), nl.cells()
	rec.Utilization = rep.utilization()
	rec.Clocks = rep.clocks(loc)
	if rec.Incremental != nil && rec.Incremental.Full == "" {
		for i := range rec.Clocks {
			c := &rec.Clocks[i]
			c.FullMHz = f.fullMHz[c.Net]
		}
	}
	rec.CriticalPaths = rep.paths(loc)
	rec.Diagnostics = notes(f.Notes)
	rec.Instances = nl.instances(rec.Top, f.Instances)
	rec.Late, rec.Signals = rep.registers(loc, rec.CriticalPaths)
	data, err := Marshal(rec)
	if err != nil {
		return nil, err
	}
	if err := f.write(f.dir+"/"+RecordFile, data); err != nil {
		return nil, err
	}
	var ds []diag.Diagnostic
	for _, c := range rec.Clocks {
		if c.Met {
			continue
		}
		d := diag.New(diag.ImplTiming, cmp.Or(c.Signal, c.Net),
			mhz(c.AchievedMHz), mhz(c.ConstraintMHz))
		if s, ok := loc.signal(nl.clockName(c.Net)); ok {
			d = d.At(s.Span.Path, s.Span.Line, s.Span.Column)
		}
		ds = append(ds, d)
	}
	return ds, nil
}

// notes are the diagnostics as the record has them.
func notes(ds []diag.Diagnostic) []Note {
	var out []Note
	for _, d := range ds {
		n := Note{Code: string(d.Code), Severity: d.Severity.String(),
			Message: d.Message}
		if d.Path != "" {
			n.Span = &Span{Path: d.Path, Line: d.Line, Column: d.Col,
				EndLine: d.EndLine, EndColumn: d.EndCol}
		}
		out = append(out, n)
	}
	return out
}

func mhz(f float64) string { return strconv.FormatFloat(f, 'f', 2, 64) }

func (f *flow) abs(name string) string {
	return env.Abs(f.Root, filepath.FromSlash(name))
}

func (f *flow) read(name string) ([]byte, error) {
	return f.Env.FS.ReadFile(f.abs(name))
}

func (f *flow) write(name string, data []byte) error {
	return env.WriteAtomic(f.Env.FS, f.abs(name), data, 0o644)
}

// reason is an error without the absolute path it names.
func reason(err error) string {
	if pe, ok := errors.AsType[*fs.PathError](err); ok {
		return pe.Err.Error()
	}
	return clip(err.Error())
}

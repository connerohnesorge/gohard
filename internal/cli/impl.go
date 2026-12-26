package cli

import (
	"cmp"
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

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/constraint"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/impl"
	"github.com/connerohnesorge/gohard/v3/internal/parts"
	"github.com/connerohnesorge/gohard/v3/internal/stdlib"
	"github.com/connerohnesorge/gohard/v3/internal/target"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
	"github.com/connerohnesorge/gohard/v3/internal/workspace"
)

func init() { lookup("impl").Run = runImpl }

// runImpl is `gohard impl [PATH...]` (#84): it checks the design as
// gohard check does and, when it has no errors, builds a bitstream with
// the open FPGA tools and writes the implementation record. A target of
// gohard.yaml (#83) gives the part, the top and the constraint files;
// flags override each. The constraint files are checked against the
// ports and the pins (#82) before any tool starts.
func runImpl(inv *Invocation) Result {
	o, problem := implOptions(inv)
	if problem != "" {
		return inv.Fail(newUsage(problem))
	}
	r := inv.NewReport()
	l := inv.LoadConfig()
	r.Diagnostics = append(r.Diagnostics, l.Diagnostics...)
	r.Source = sources(l, nil)
	if hasTool(r.Diagnostics) {
		return Result{Report: r}
	}
	cwd, err := inv.Env.FS.Getwd()
	if err != nil {
		r.Diagnostics = append(r.Diagnostics,
			workspace.Unreadable(".", err))
		return Result{Report: r}
	}
	o.Root = l.Root
	o.Config = []impl.File{{Path: config.FileName, Data: l.Source,
		Role: impl.RoleConfig}}
	if inv.IsSet("reports") {
		implReports(inv, r, l, cwd, o)
		return Result{Report: r}
	}
	t, problem := implTarget(inv, r, l, &o)
	if problem != "" {
		r.Diagnostics = append(r.Diagnostics, newUsage(problem))
	}
	if t == nil {
		return Result{Report: r}
	}
	for _, f := range t.Files {
		o.Constraints = append(o.Constraints, impl.File{Path: f.Path,
			Data: []byte(f.Text), Role: "constraints"})
	}
	read := func(name, role string) (impl.File, bool) {
		abs, rel := rootRelative(l.Root, env.Abs(cwd,
			filepath.FromSlash(name)))
		data, err := inv.Env.FS.ReadFile(abs)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			r.Diagnostics = append(r.Diagnostics,
				diag.New(diag.CLIMissingPath, name))
		case err != nil:
			r.Diagnostics = append(r.Diagnostics,
				workspace.Unreadable(name, err))
		}
		return impl.File{Path: rel, Data: data, Role: role}, err == nil
	}
	for _, name := range inv.Strings("constraints") {
		if f, ok := read(name, "constraints"); ok {
			o.Constraints = append(o.Constraints, f)
			if c := constraint.FormatOf(f.Path); c !=
				constraint.FormatNone {
				t.Files = append(t.Files, constraint.Parse(f.Path, c,
					f.Data))
			}
		}
	}
	if name := inv.String("netlist"); name != "" {
		f, _ := read(name, "netlist")
		if strings.EqualFold(path.Ext(name), ".json") {
			o.Frontend = impl.Mapped{JSON: f.Data,
				Inputs: []impl.File{f}}
		} else {
			o.Frontend = impl.RTLIL{Text: f.Data,
				Inputs: []impl.File{f}}
		}
		o.Top = t.Config.Top[strings.LastIndexByte(t.Config.Top, '.')+1:]
		r.Diagnostics = append(r.Diagnostics, t.Check()...)
	} else {
		implVHDL(inv, r, l, cwd, t, &o)
	}
	r.Source = withFiles(r.Source, t.Files)
	if r.Exit() != diag.ExitClean && hasErrors(r) ||
		inv.Ctx.Err() != nil {
		return Result{Report: r}
	}
	rec, ds := impl.Run(inv.Ctx, o)
	r.Diagnostics = append(r.Diagnostics, ds...)
	if rec != nil {
		inv.Logf("%s", implSummary(rec))
	}
	return Result{Report: r}
}

func hasErrors(r *diag.Report) bool {
	return r.Counts().Errors > 0 || len(r.Incomplete) > 0
}

var genericName = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*=`)

// implOptions reads the flags; problem is a cli/usage message.
func implOptions(inv *Invocation) (o impl.Options, problem string) {
	o = impl.Options{Env: inv.Env, Gohard: Version, Log: inv.Logf,
		Seed:               inv.Int("seed"),
		Incremental:        inv.Bool("incremental"),
		AllowUnconstrained: inv.Bool("allow-unconstrained")}
	var err error
	if p := inv.String("part"); p != "" {
		o.Part, err = impl.ParsePart(p, inv.String("chip"))
		if err != nil {
			return o, err.Error()
		}
	}
	o.Target = inv.String("target")
	if o.Target != "" && !impl.ValidTarget(o.Target) {
		return o, "--target " + strconv.Quote(o.Target) + " must be " +
			"letters, digits, _, . and -, and not start with a dot"
	}
	o.Timeout, err = time.ParseDuration(inv.String("timeout"))
	if err != nil || o.Timeout <= 0 {
		return o, "--timeout must be a duration such as 90s or 30m, " +
			"not " + strconv.Quote(inv.String("timeout"))
	}
	if s := inv.String("freq"); s != "" {
		o.FreqMHz, err = strconv.ParseFloat(s, 64)
		if err != nil || !(o.FreqMHz > 0 && o.FreqMHz < 1e5) {
			return o, "--freq must be a frequency in MHz, not " +
				strconv.Quote(s)
		}
	}
	for _, g := range inv.Strings("generic") {
		if !genericName.MatchString(g) {
			return o, "--generic must be NAME=VALUE, not " +
				strconv.Quote(g)
		}
	}
	if inv.IsSet("reports") {
		for _, n := range []string{"allow-unconstrained", "chip",
			"constraints", "freq", "frontend", "generic",
			"incremental", "netlist", "part", "seed", "timeout"} {
			if inv.IsSet(n) {
				return o, "--reports runs no tool: it takes no --" + n
			}
		}
	}
	if n := inv.String("netlist"); n != "" {
		switch strings.ToLower(path.Ext(n)) {
		case ".il", ".rtlil", ".json":
		default:
			return o, "--netlist takes a .il or .json file, not " +
				strconv.Quote(n)
		}
		if len(inv.Args) > 0 || inv.IsSet("generic") ||
			inv.IsSet("frontend") {
			return o, "--netlist replaces the VHDL: it takes no " +
				"PATH, --generic or --frontend"
		}
	}
	return o, ""
}

// implTarget finds the target to build: the one --target names, or the
// only one when neither --target nor --part is given. --part, --chip,
// --top and --constraints replace what it says, and with --part alone
// there is no target of gohard.yaml. It loads the target's files and
// sets the part and the target of o. It returns nil when the part is
// not known; problem is a cli/usage message.
func implTarget(inv *Invocation, r *diag.Report, l config.Loaded,
	o *impl.Options,
) (t *target.Target, problem string) {
	flagPart, chip := inv.String("part"), inv.String("chip")
	c, ok := l.Config.Target(o.Target)
	if !ok && flagPart == "" {
		var names []string
		for _, t := range l.Config.Targets {
			names = append(names, t.Name)
		}
		all := strings.Join(names, ", ")
		switch {
		case o.Target != "" && len(names) > 0:
			return nil, "gohard.yaml has no target " + o.Target +
				", only " + all
		case o.Target != "":
			return nil, "gohard.yaml has no target " + o.Target +
				"; without one, gohard impl needs --part, such as " +
				"ice40-up5k-sg48"
		case len(names) == 0:
			return nil, "gohard impl needs --part, such as " +
				"ice40-up5k-sg48, or a target in gohard.yaml"
		case len(names) > 1:
			return nil, "gohard.yaml has several targets (" + all +
				"); name one with --target"
		}
		c = l.Config.Targets[0]
	}
	if c.Name != "" {
		o.Target = c.Name
	}
	var err error
	switch {
	case flagPart != "":
		c.Part, c.Family = flagPart, chip
		c.Board, c.ChipDB = "", config.Folder{}
	case chip != "":
		name := c.Part
		if b, ok := parts.LookupBoard(c.Board); ok {
			name = b.Part
		}
		if o.Part, err = impl.ParsePart(name, chip); err != nil {
			return nil, "target " + c.Name + ": " + err.Error()
		}
		c.Family = chip
	}
	if inv.IsSet("top") {
		c.Top = inv.String("top")
	}
	if inv.IsSet("constraints") {
		c.Constraints = nil // read by the caller
	}
	c.Constraints = slices.Clone(c.Constraints)
	for i, f := range c.Constraints {
		// No absolute path gets into the record.
		if env.IsRooted(filepath.FromSlash(f.Path)) {
			_, c.Constraints[i].Path = rootRelative(l.Root, f.Path)
		}
	}
	loader := target.Loader{Read: target.FSReader(inv.Env.FS, l.Root)}
	t, ds := loader.Load(c)
	r.Diagnostics = append(r.Diagnostics, ds...)
	if t.Part.Name == "" {
		return nil, "" // reported by Load
	}
	if err := impl.Buildable(t.Part); err != nil {
		return nil, "target " + c.Name + ": " + err.Error()
	}
	o.Part = t.Part
	if o.Target == "" {
		o.Target = strings.NewReplacer("/", "-").Replace(
			strings.ToLower(impl.Describe(o.Part).Name))
		t.Config.Name = o.Target
	}
	t.Generics = inv.Strings("generic")
	// nextpnr-himbaechel cannot place a port by itself.
	t.AllowUnconstrained = o.AllowUnconstrained &&
		o.Part.Family != parts.Gowin
	return t, ""
}

// implVHDL analyzes the project as gohard check does, adding what it
// finds to r, and sets the VHDL front end of o.
func implVHDL(inv *Invocation, r *diag.Report, l config.Loaded,
	cwd string, t *target.Target, o *impl.Options,
) {
	if in := implAnalyze(inv, r, l, cwd); in.res != nil {
		implDesign(inv, r, in, t, o)
	}
}

// implAnalyze is what gohard impl and gohard check have in common; in.res
// is nil after an error.
func implAnalyze(inv *Invocation, r *diag.Report, l config.Loaded,
	cwd string,
) (in simInput) {
	add := func(ds ...diag.Diagnostic) {
		r.Diagnostics = append(r.Diagnostics, ds...)
	}
	add(stdlib.Verify(inv.Ctx)...)
	add(stdlib.InternalErrors(inv.Ctx)...)
	found := workspace.Discover(inv.Env.FS, workspace.Options{
		Root: l.Root, Dir: cwd, Paths: inv.Args,
		Exclude: l.Config.Exclude,
	})
	add(found.Diagnostics...)
	r.Files = len(found.Files)
	srcs, ds := workspace.Read(inv.Env.Jobs, inv.Jobs, inv.Env.FS,
		found.Files, 0)
	add(ds...)
	r.Source = sources(l, srcs)
	if len(found.Files) == 0 && !hasTool(r.Diagnostics) {
		add(diag.New(diag.CLINoFiles, searched(inv.Args)))
	}
	if hasTool(r.Diagnostics) {
		return in
	}
	ctx := contextSources(inv, l.Root, cwd, l.Config.Exclude,
		found.Files)
	cfg, libs := libraryFolders(inv, l.Root, l.Config, found.Files, ctx)
	in = simInput{root: l.Root, cfg: cfg, files: srcs,
		context: append(ctx, libs...)}
	res := analyzeSources(inv, r, cfg, srcs, in.context, l.Root)
	if !hasErrors(r) {
		in.res = res
	}
	return in
}

// implDesign selects the files below the top entity and checks the
// target against its ports; o is complete only without errors.
func implDesign(inv *Invocation, r *diag.Report, in simInput,
	t *target.Target, o *impl.Options,
) {
	res := in.res
	fromFile := t.Config.Top != "" && !inv.IsSet("top")
	d, err := impl.Select(res, t.Config.Top)
	if err != nil && !fromFile {
		r.Diagnostics = append(r.Diagnostics, newUsage(err.Error()))
		return
	}
	if t.Config.Top == "" {
		t.Config.Top = d.Top
	}
	// A wrong top of gohard.yaml is reported at its line.
	r.Diagnostics = append(r.Diagnostics, t.Bind(res)...)
	r.Diagnostics = append(r.Diagnostics, t.Check()...)
	r.Diagnostics = append(r.Diagnostics, unwritable(t)...)
	if hasErrors(r) {
		return
	}
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, newUsage(err.Error()))
		return
	}
	o.Top, o.Signals, o.Instances = d.Top, d.Signals, d.Instances
	front := inv.String("frontend")
	device, native := impl.NativeDevice(o.Part)
	if front == "auto" {
		front = "ghdl"
		if native {
			front = "gohard"
		}
	}
	if front != "gohard" {
		o.Frontend = impl.VHDL{Files: d.Files, Standard: in.cfg.Standard,
			Top: d.Top, Generics: inv.Strings("generic"),
			Plugin: front == "ghdl-plugin"}
		return
	}
	if !native {
		r.Diagnostics = append(r.Diagnostics, newUsage(
			"--frontend gohard builds for the iCE40 UP5K, HX1K and "+
				"HX8K, not for "+impl.Describe(o.Part).Name+
				"; use --frontend ghdl"))
		return
	}
	for i := range o.Signals {
		o.Signals[i].Name = o.Signals[i].Path // GoHard's names
	}
	implNative(inv, r, in, t, d, o, techmap.Options{Device: device,
		DSP: device == techmap.UP5K})
}

// implNative is --frontend gohard: it synthesizes and maps the design
// (#75, #99) and sets the front end of o, unless there is an error in r.
func implNative(inv *Invocation, r *diag.Report, in simInput,
	t *target.Target, d impl.Design, o *impl.Options, m techmap.Options,
) {
	defer func() {
		if slices.ContainsFunc(r.Diagnostics, func(d diag.Diagnostic) bool {
			return d.Severity == diag.Error &&
				strings.HasPrefix(string(d.Code), "synth/")
		}) {
			inv.Logf("GoHard cannot synthesize this design; " +
				"--frontend ghdl builds with GHDL and Yosys instead")
		}
	}()
	s, ok := newSynthesis(inv, r, in)
	if !ok {
		return
	}
	ir := s.run(r, t.Config.Top)
	if ir == nil || hasErrors(r) {
		return
	}
	texts := s.texts(ir)
	ir = s.mapSynth(r, ir, m)
	if ir == nil || hasErrors(r) {
		return
	}
	text, err := impl.MappedJSON(ir, t.Top.Ports, texts)
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, diag.New(
			diag.SynthUnsupported, err.Error()))
		return
	}
	o.Frontend = impl.GoHard{JSON: text, Files: d.Files,
		Generics: inv.Strings("generic")}
	o.Notes = slices.DeleteFunc(slices.Clone(r.Diagnostics),
		func(d diag.Diagnostic) bool {
			return !strings.HasPrefix(string(d.Code), "synth/")
		})
}

// unwritable reports the one-bit elements of record ports: nextpnr
// 0.11.1 takes the "[n]" of such a port for a bit number and crashes
// when it writes the placed netlist, which the record is made from.
func unwritable(t *target.Target) []diag.Diagnostic {
	var ds []diag.Diagnostic
	if t.Top == nil {
		return nil
	}
	for _, p := range t.Top.Ports {
		if p.Field != "" && p.Shape == constraint.Scalar {
			ds = append(ds, diag.New(diag.ImplRejected, t.Part.Tool(),
				"it crashes on the record element "+p.Name()+
					", a port of one bit; make it a vector of two or "+
					"more bits or a port of its own").At(p.Path,
				p.Line, p.Col).To(p.Line, p.EndCol))
		}
	}
	return ds
}

// implSummary is the log line of a finished build.
func implSummary(rec *impl.Record) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s for %s: %s/%s/%s", rec.Top,
		cmp.Or(rec.Part.Name, "a part the reports do not name"),
		impl.Dir, rec.Target,
		cmp.Or(rec.Bitstream.Path, impl.RecordFile))
	for _, c := range rec.Clocks {
		name := c.Signal
		if name == "" {
			name = c.Net
		}
		fmt.Fprintf(&b, "; %s %.2f MHz (constraint %.2f)", name,
			c.AchievedMHz, c.ConstraintMHz)
	}
	switch i := rec.Incremental; {
	case i == nil:
	case i.Full != "":
		b.WriteString("; built in full: " + i.Full)
	default:
		fmt.Fprintf(&b, "; kept %d of %d cells, %d of %d arcs",
			i.CellsKept, i.Cells, i.ArcsKept, i.Arcs)
		if rec.Part.Family == "ecp5" {
			b.WriteString("; no tool checks what an incremental ECP5 " +
				"bitstream does: build in full for a release")
		}
	}
	return b.String()
}

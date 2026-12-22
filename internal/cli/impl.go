package cli

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/stdlib"
	"github.com/connerohnesorge/gohard/v2/internal/workspace"
)

func init() { lookup("impl").Run = runImpl }

// runImpl is `gohard impl [PATH...]` (#84): it checks the design as
// gohard check does and, when it has no errors, builds a bitstream with
// the open FPGA tools and writes the implementation record. The part
// and the constraint files come from flags until gohard.yaml has
// targets (#83).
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
		o.Top = inv.String("top")
	} else {
		implVHDL(inv, r, l, cwd, &o)
	}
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
		AllowUnconstrained: inv.Bool("allow-unconstrained")}
	var err error
	if inv.String("part") == "" {
		return o, "gohard impl needs --part, such as ice40-up5k-sg48"
	}
	o.Part, err = impl.ParsePart(inv.String("part"), inv.String("chip"))
	if err != nil {
		return o, err.Error()
	}
	o.Target = inv.String("target")
	if o.Target == "" {
		o.Target = strings.NewReplacer("/", "-", ":", "-").Replace(
			strings.ToLower(o.Part.Name))
	}
	if !impl.ValidTarget(o.Target) {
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

// implVHDL analyzes the project as gohard check does, adding what it
// finds to r, and sets the VHDL front end of o.
func implVHDL(inv *Invocation, r *diag.Report, l config.Loaded,
	cwd string, o *impl.Options,
) {
	add := func(ds ...diag.Diagnostic) {
		r.Diagnostics = append(r.Diagnostics, ds...)
	}
	add(stdlib.Verify(inv.Ctx)...)
	add(stdlib.InternalErrors(inv.Ctx)...)
	found := workspace.Discover(inv.Env.FS, workspace.Options{
		Root: l.Root, Dir: cwd, Paths: inv.Args,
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
		return
	}
	ctx := contextSources(inv, l.Root, cwd, found.Files)
	cfg, libs := libraryFolders(inv, l.Root, l.Config, found.Files, ctx)
	res := analyzeSources(inv, r, cfg, srcs, append(ctx, libs...),
		l.Root)
	if res == nil || hasErrors(r) {
		return
	}
	implDesign(inv, r, cfg, res, o)
}

func implDesign(inv *Invocation, r *diag.Report, cfg config.Config,
	res *sema.Result, o *impl.Options,
) {
	d, err := impl.Select(res, inv.String("top"))
	if err != nil {
		r.Diagnostics = append(r.Diagnostics, newUsage(err.Error()))
		return
	}
	o.Top, o.Signals = d.Top, d.Signals
	o.Frontend = impl.VHDL{Files: d.Files, Standard: cfg.Standard,
		Top: d.Top, Generics: inv.Strings("generic"),
		Plugin: inv.String("frontend") == "ghdl-plugin"}
}

// implSummary is the log line of a finished build.
func implSummary(rec *impl.Record) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s for %s: %s/%s/%s", rec.Top, rec.Part.Name,
		impl.Dir, rec.Target, rec.Bitstream.Path)
	for _, c := range rec.Clocks {
		name := c.Signal
		if name == "" {
			name = c.Net
		}
		fmt.Fprintf(&b, "; %s %.2f MHz (constraint %.2f)", name,
			c.AchievedMHz, c.ConstraintMHz)
	}
	return b.String()
}

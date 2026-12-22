package cli

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/diff"
	"github.com/connerohnesorge/gohard/v2/internal/trace/fst"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

// traceFlags are the flags of gohard trace; exportFlags and diffFlags
// say which belong to which of its commands.
var traceFlags = []Flag{
	{
		Name: "all", Kind: Bool,
		Usage: "diff: report every difference, not only the first",
	},
	{
		Name: "clock", Kind: String, Value: "SIGNAL",
		Usage: "diff: compare the values at the rising edges of " +
			"SIGNAL (modes sampled, gold and gate)",
	},
	{
		Name: "falling", Kind: Bool,
		Usage: "diff: use the falling edges of --clock",
	},
	{
		Name: "format", Kind: String, Value: "FORMAT",
		Usage: "export: vcd, fst or ghw (required); diff: text " +
			"(the default) or json",
	},
	{
		Name: "map", Kind: String, Value: "FILE",
		Usage: "diff: map file relating the names of the two traces",
	},
	{
		Name: "mode", Kind: String, Value: "MODE", Default: "exact",
		Enum: diff.ModeNames(),
		Usage: "diff: what counts as a difference: " +
			strings.Join(diff.ModeNames(), ", "),
	},
	{
		Name: "out", Short: "o", Kind: String, Value: "FILE",
		Usage: "export: write to FILE (a temp file, then rename) " +
			"instead of standard output; diff: write both traces to an " +
			"FST file, below the scopes a and b",
	},
	{
		Name: "strict", Kind: Bool,
		Usage: "diff: a signal that only one trace has is a difference " +
			"in every mode",
	},
}

var exportFlags = []string{"format", "out"}

// runTrace is `gohard trace export` and `gohard trace diff`.
func runTrace(inv *Invocation) Result {
	if inv.Args[0] == "diff" {
		return runTraceDiff(inv)
	}
	for _, f := range traceFlags {
		if inv.IsSet(f.Name) && !slices.Contains(exportFlags, f.Name) {
			return inv.usage("gohard trace export takes no --" + f.Name)
		}
	}
	return runTraceExport(inv)
}

// openTrace opens the trace file arg of the command line.
func openTrace(inv *Invocation, arg string) (*trace.Reader,
	[]diag.Diagnostic,
) {
	shown := filepath.ToSlash(arg)
	r, err := trace.Open(inv.Env.FS, arg)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, []diag.Diagnostic{diag.New(diag.CLIMissingPath, shown)}
	}
	if err != nil {
		return nil, []diag.Diagnostic{diag.New(diag.TraceInvalid, shown,
			strings.TrimPrefix(errReason(err), "trace: "))}
	}
	return r, nil
}

// sameFile reports whether two arguments of the command line name one
// file.
func sameFile(inv *Invocation, a, b string) bool {
	cwd, err := inv.Env.FS.Getwd()
	if err == nil && env.Abs(cwd, a) == env.Abs(cwd, b) {
		return true
	}
	x, err1 := inv.Env.FS.Stat(a)
	y, err2 := inv.Env.FS.Stat(b)
	return err1 == nil && err2 == nil && os.SameFile(x, y)
}

// runTraceDiff is `gohard trace diff A B` (#76). It exits 0 when the
// traces are the same, 1 when they differ and 2 when they cannot be
// compared.
func runTraceDiff(inv *Invocation) Result {
	if len(inv.Args) != 3 {
		return inv.usage("gohard trace diff takes two trace files")
	}
	format := inv.String("format")
	if format != "" && format != "text" && format != "json" {
		return inv.usage("--format of gohard trace diff must be text or " +
			"json, not " + strconv.Quote(format))
	}
	mode, _ := diff.ParseMode(inv.String("mode")) // Enum
	o := diff.Options{Mode: mode, Clock: inv.String("clock"),
		Falling: inv.Bool("falling"), Strict: inv.Bool("strict")}
	if inv.Bool("all") {
		o.Max = -1
	}
	switch {
	case o.Falling && o.Clock == "":
		return inv.usage("--falling needs --clock")
	case mode == diff.Sampled && o.Clock == "":
		return inv.usage("--mode sampled needs --clock")
	case o.Clock != "" && (mode == diff.Exact || mode == diff.Settled):
		return inv.usage("--clock needs --mode sampled, gold or gate")
	}
	if inv.IsSet("out") {
		inputs := slices.Clone(inv.Args[1:])
		if inv.IsSet("map") {
			inputs = append(inputs, inv.String("map"))
		}
		for _, in := range inputs {
			if sameFile(inv, in, inv.String("out")) {
				return inv.usage("--out of gohard trace diff names its " +
					"input " + filepath.ToSlash(in))
			}
		}
	}
	nameA, nameB := filepath.ToSlash(inv.Args[1]),
		filepath.ToSlash(inv.Args[2])
	a, ds := openTrace(inv, inv.Args[1])
	b, more := openTrace(inv, inv.Args[2])
	if ds = append(ds, more...); len(ds) > 0 {
		return inv.Fail(ds...)
	}
	if inv.IsSet("map") {
		file := inv.String("map")
		shown := filepath.ToSlash(file)
		data, err := inv.Env.FS.ReadFile(file)
		if errors.Is(err, fs.ErrNotExist) {
			return inv.Fail(diag.New(diag.CLIMissingPath, shown))
		}
		if err == nil {
			o.Map, err = tracemap.Parse(data)
		}
		if err != nil {
			return inv.Fail(diag.New(diag.TraceMapInvalid, shown,
				errReason(err)))
		}
	}
	bad := func(err error) Result {
		return inv.Fail(diag.New(diag.TraceIncomparable, nameA, nameB,
			strings.TrimPrefix(errReason(err), "trace: ")))
	}
	rep, err := diff.Run(a, b, o)
	if err != nil {
		return bad(err)
	}
	if inv.IsSet("out") {
		t, steps, err := diff.Combine(a, b)
		if err != nil {
			return bad(err)
		}
		data, err := fst.Exporter{}.ExportSteps(t, steps)
		if err != nil {
			return bad(err)
		}
		out := inv.String("out")
		if err := env.WriteAtomic(inv.Env.FS, out, data, 0); err != nil {
			return inv.Fail(diag.New(diag.CLIOutputFailed,
				filepath.ToSlash(out), errReason(err)))
		}
	}
	res := Result{}
	if !rep.Same() {
		res.Exit = 1
	}
	if format != "json" {
		res.Stdout = []byte(rep.Text(nameA, nameB))
	} else if res.Stdout, err = rep.JSON(nameA, nameB); err != nil {
		return bad(err)
	}
	return res
}

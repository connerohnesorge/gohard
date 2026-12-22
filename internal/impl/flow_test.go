package impl_test

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/impl/replay"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// The recorded blinky builds of tools/oracle (testdata/fpga), replayed
// in a simulated environment.

const fpgaDir = "../../testdata/fpga/"

func load(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(fpgaDir + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func recording(t testing.TB, name string) replay.Recording {
	t.Helper()
	r, err := replay.Decode(load(t, name))
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// blinky are the options tools/oracle recorded target up5k with.
func blinky(t testing.TB, e env.Env) impl.Options {
	t.Helper()
	part, err := impl.ParsePart("ice40-up5k-sg48", "")
	if err != nil {
		t.Fatal(err)
	}
	d, err := impl.Select(sema.Analyze(sema.Input{
		Config: config.Defaults(), Files: []sema.Source{{
			Path: "blinky.vhd", Text: load(t, "blinky/blinky.vhd")}},
	}), "")
	if err != nil {
		t.Fatal(err)
	}
	return impl.Options{Env: e, Root: "/w", Target: "up5k",
		Gohard: "oracle", Part: part, Seed: 1, Top: d.Top,
		Timeout: 10 * time.Minute, Signals: d.Signals,
		Instances: d.Instances,
		Frontend: impl.VHDL{Standard: "2008", Top: d.Top,
			Files: d.Files},
		Constraints: []impl.File{{Path: "up5k.pcf",
			Role: "constraints", Data: load(t, "blinky/up5k.pcf")}},
	}
}

func world() env.Env { return simenv.New(simenv.Options{Dir: "/w"}).Env() }

// wrap runs hook before every program.
type wrap struct {
	env.Executor
	hook func(name string, c env.Command) (env.Result, error, bool)
}

func (w wrap) Run(ctx context.Context, c env.Command) (env.Result, error) {
	name := c.Path[strings.LastIndexByte(c.Path, '/')+1:]
	if r, err, done := w.hook(name, c); done {
		return r, err
	}
	return w.Executor.Run(ctx, c)
}

func codes(ds []diag.Diagnostic) string {
	var out []string
	for _, d := range ds {
		out = append(out, string(d.Code))
	}
	return strings.Join(out, " ")
}

const recordPath = "/w/.gohard/impl/up5k/record.json"

func TestRunReplay(t *testing.T) {
	e := world()
	e.Executor = recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS)
	rec, ds := impl.Run(context.Background(), blinky(t, e))
	if rec == nil || len(ds) != 0 {
		t.Fatalf("Run: %v", ds)
	}
	first, err := e.FS.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(first, load(t, "blinky/golden/up5k.record.json")) {
		t.Error("the record is not the golden one")
	}
	// A second run in the same folder gives the same bytes.
	if _, ds := impl.Run(context.Background(), blinky(t, e)); ds != nil {
		t.Fatal(ds)
	}
	second, _ := e.FS.ReadFile(recordPath)
	if !bytes.Equal(first, second) {
		t.Error("two runs wrote different records")
	}
	back, err := impl.Unmarshal(first)
	if err != nil {
		t.Fatal(err)
	}
	if text, err := impl.Marshal(back); err != nil ||
		!bytes.Equal(text, first) {
		t.Errorf("the record does not round-trip: %v", err)
	}
}

// TestRunFailures makes one program fail in each way the flow tells
// apart. No failure leaves a record, not even an older one.
func TestRunFailures(t *testing.T) {
	exit := func(code int, stderr string) (env.Result, error, bool) {
		return env.Result{ExitCode: code, Stderr: []byte(stderr)}, nil,
			true
	}
	for _, c := range []struct {
		name, tool string
		hook       func() (env.Result, error, bool)
		code       diag.Code
		msg        string
		exit       int
	}{
		{"ghdl error at a place", "ghdl",
			func() (env.Result, error, bool) {
				return exit(1, "blinky.vhd:20:7:error: no such thing\n")
			}, diag.ImplRejected, "ghdl: no such thing", 1},
		{"ghdl crash", "ghdl", func() (env.Result, error, bool) {
			return exit(1, "raised ADA.ASSERTIONS.ASSERTION_ERROR : "+
				"netlists.adb:970\n")
		}, diag.ImplToolFailed, "netlists.adb:970", 2},
		{"yosys abort", "yosys", func() (env.Result, error, bool) {
			return exit(1, "ERROR: Abort in src/ghdl.cc:93.\n")
		}, diag.ImplToolFailed, "Abort in src/ghdl.cc:93", 2},
		{"yosys rejects", "yosys", func() (env.Result, error, bool) {
			return exit(1, "ERROR: Multiple drivers.\n")
		}, diag.ImplRejected, "yosys: Multiple drivers", 1},
		{"ghdl error without a place", "ghdl",
			func() (env.Result, error, bool) {
				return exit(1, "/opt/bin/ghdl:error: no generic "+
					"\"nope\" for -g\n")
			}, diag.ImplRejected, "ghdl: no generic \"nope\" for -g", 1},
		{"ghdl.exe error without a place", "ghdl",
			func() (env.Result, error, bool) {
				return exit(1, "C:\\g h\\ghdl.exe:error: no top\r\n")
			}, diag.ImplRejected, "ghdl: no top", 1},
		{"abc fails", "yosys", func() (env.Result, error, bool) {
			return exit(1, "ERROR: ABC: execution of command \"x\" "+
				"failed: return code 139.\n")
		}, diag.ImplToolFailed, "return code 139", 2},
		{"nextpnr rejects", "nextpnr-ice40",
			func() (env.Result, error, bool) {
				return exit(125, "ERROR: package does not have a pin "+
					"named '99' (on line 3)\nERROR: Loading PCF "+
					"failed.\n")
			}, diag.ImplRejected, "a pin named '99'", 1},
		{"no reason given", "icepack",
			func() (env.Result, error, bool) { return exit(7, "") },
			diag.ImplToolFailed, "exit status 7", 2},
		{"python traceback", "icepack",
			func() (env.Result, error, bool) {
				return exit(1, "Traceback (most recent call last):\n"+
					"  File \"x\", line 1\nKeyError: 'A'\n")
			}, diag.ImplToolFailed, "KeyError: 'A'", 2},
		{"timeout", "nextpnr-ice40",
			func() (env.Result, error, bool) {
				return env.Result{Stderr: []byte("Info: busy\n")},
					env.ErrTimeout, true
			}, diag.ImplTimeout, "stopped after 10m0s", 2},
		{"does not start", "yosys",
			func() (env.Result, error, bool) {
				return env.Result{}, &fs.PathError{Op: "exec",
					Path: "/w/x", Err: errors.New("bad format")}, true
			}, diag.ImplToolFailed, "failed: bad format", 2},
		{"no output file", "nextpnr-ice40",
			func() (env.Result, error, bool) { return exit(0, "") },
			diag.ImplToolFailed, "it did not write", 2},
	} {
		t.Run(c.name, func(t *testing.T) {
			e := world()
			good := recording(t, "blinky/golden/up5k.replay.gz").
				Executor(e.FS)
			e.Executor = good
			if r, _ := impl.Run(context.Background(),
				blinky(t, e)); r == nil {
				t.Fatal("the first run failed")
			}
			e.Executor = wrap{good, func(name string, cmd env.Command) (
				env.Result, error, bool,
			) {
				if name != c.tool || cmd.Dir == "" {
					return env.Result{}, nil, false
				}
				return c.hook()
			}}
			rec, ds := impl.Run(context.Background(), blinky(t, e))
			if rec != nil || codes(ds) != string(c.code) ||
				!strings.Contains(ds[0].Message, c.msg) {
				t.Fatalf("got %v", ds)
			}
			if got := diag.ExitCode(ds, false, diag.NoSignal); got !=
				c.exit {
				t.Errorf("exit %d, want %d", got, c.exit)
			}
			if c.name == "ghdl error at a place" &&
				(ds[0].Path != "blinky.vhd" || ds[0].Line != 20) {
				t.Errorf("position %s:%d", ds[0].Path, ds[0].Line)
			}
			if _, err := e.FS.Lstat(recordPath); err == nil {
				t.Error("a failed run left a record")
			}
		})
	}
}

// TestRunRemovesOldResults: nothing of an earlier build, also one for
// another family, is left beside the new record.
func TestRunRemovesOldResults(t *testing.T) {
	e := world()
	e.Executor = recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS)
	const dir = "/w/.gohard/impl/up5k"
	if err := e.FS.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"design.bit", "design.config",
		"design.fs", "design.il"} {
		err := e.FS.WriteFile(dir+"/"+n, []byte("old"), 0o644)
		if err != nil {
			t.Fatal(err)
		}
	}
	if rec, ds := impl.Run(context.Background(),
		blinky(t, e)); rec == nil {
		t.Fatal(ds)
	}
	entries, err := e.FS.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, x := range entries {
		got = append(got, x.Name())
	}
	if want := "design.asc design.bin design.v ghdl.log netlist.json " +
		"nextpnr.log pack.log placed.json record.json report.json " +
		"yosys.log"; strings.Join(got, " ") != want {
		t.Errorf("got %v", got)
	}
}

// TestMappedTop: a mapped netlist has its own top, so another name would
// only make the record wrong.
func TestMappedTop(t *testing.T) {
	e := world()
	e.Executor = simenv.NewExecutor(nil, nil)
	o := blinky(t, e)
	o.Frontend = impl.Mapped{JSON: []byte(`{"modules":{"blinky":` +
		`{"ports":{"clk":{"direction":"input","bits":[2]}}}}}`)}
	for top, want := range map[string]string{
		"blinky": "impl/tool-missing", "": "impl/tool-missing",
		"other": "cli/usage"} {
		o.Top = top
		if _, ds := impl.Run(context.Background(),
			o); codes(ds) != want {
			t.Errorf("top %q: %v", top, ds)
		}
	}
}

func TestRunToolMissing(t *testing.T) {
	e := world()
	e.Executor = simenv.NewExecutor(nil, nil)
	rec, ds := impl.Run(context.Background(), blinky(t, e))
	if rec != nil || codes(ds) != "impl/tool-missing" ||
		!strings.Contains(ds[0].Message,
			"ghdl, icepack, nextpnr-ice40, yosys") {
		t.Fatalf("got %v", ds)
	}
}

func TestRunToolVersion(t *testing.T) {
	e := world()
	e.Executor = wrap{recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS), func(name string, c env.Command) (env.Result,
		error, bool,
	) {
		if name == "nextpnr-ice40" && c.Dir == "" {
			return env.Result{Stderr: []byte(`"nextpnr-ice40" -- ` +
					"Next Generation Place and Route (Version 9.9)\n")},
				nil, true
		}
		return env.Result{}, nil, false
	}}
	rec, ds := impl.Run(context.Background(), blinky(t, e))
	if rec == nil || codes(ds) != "impl/tool-version" ||
		ds[0].Severity != diag.Warning {
		t.Fatalf("got %v", ds)
	}
	if !slices.Contains(rec.Tools, impl.Tool{Name: "nextpnr-ice40",
		Version: "9.9"}) {
		t.Errorf("tools %v", rec.Tools)
	}
}

func TestRunInterrupted(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := world()
	e.Executor = wrap{recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS), func(name string, c env.Command) (env.Result,
		error, bool,
	) {
		if name == "yosys" && c.Dir != "" {
			cancel()
			return env.Result{}, ctx.Err(), true
		}
		return env.Result{}, nil, false
	}}
	if rec, ds := impl.Run(ctx, blinky(t, e)); rec != nil || ds != nil {
		t.Fatalf("got %v, %v", rec, ds)
	}
}

func TestRunConstraints(t *testing.T) {
	file := func(n string) impl.File {
		return impl.File{Path: n, Role: "constraints"}
	}
	for _, c := range []struct {
		name  string
		files []impl.File
		allow bool
		want  string
	}{
		{"none", nil, false, "impl/unconstrained"},
		{"timing only", []impl.File{file("t.sdc")}, false,
			"impl/unconstrained"},
		{"another family", []impl.File{file("a.lpf")}, false,
			"cli/usage"},
		{"two", []impl.File{file("a.pcf"), file("b.PCF")}, false,
			"cli/usage"},
	} {
		e := world()
		e.Executor = simenv.NewExecutor(nil, nil)
		o := blinky(t, e)
		o.Constraints, o.AllowUnconstrained = c.files, c.allow
		if _, ds := impl.Run(context.Background(),
			o); codes(ds) != c.want {
			t.Errorf("%s: %v", c.name, ds)
		}
	}
}

// TestFrontends checks the programs each front end runs: GoHard's own
// netlists plug in without touching the flow.
func TestFrontends(t *testing.T) {
	golden := recording(t, "blinky/golden/up5k.replay.gz")
	var netlist []byte
	for _, r := range golden.Runs {
		for n, data := range r.Files {
			if strings.HasSuffix(n, "/netlist.json") {
				netlist = data
			}
		}
	}
	in := []impl.File{{Path: "n", Data: []byte("x"), Role: "netlist"}}
	vhdl := blinky(t, env.Env{}).Frontend.(impl.VHDL)
	vhdl.Plugin = true
	vhdl.Generics = []string{"WIDTH=24"}
	const dir = ".gohard/impl/up5k/"
	const synth = "synth_ice40 -device u -dsp -top blinky -json " + dir +
		"netlist.json"
	for _, c := range []struct {
		fe    impl.Frontend
		tools string
		yosys string
	}{
		{impl.RTLIL{Text: []byte("module\n"), Inputs: in},
			"icepack nextpnr-ice40 yosys",
			"-q -T -p read_rtlil " + dir + "design.il; " + synth},
		{impl.Mapped{JSON: netlist, Inputs: in},
			"icepack nextpnr-ice40", ""},
		{impl.GoHard{JSON: netlist, Files: in, Generics: vhdl.Generics},
			"icepack nextpnr-ice40", ""},
		{vhdl, "ghdl-plugin icepack nextpnr-ice40 yosys",
			"-q -T -m ghdl -p ghdl --no-formal --std=08 -gWIDTH=24 --work=work " +
				"blinky.vhd -e blinky; " + synth},
	} {
		so := "/nix/store/p79ycna1x2v1xfxdyf9viaq1racvnc4z-" +
			"yosys-0.72/share/yosys/plugins/ghdl.so"
		e := simenv.New(simenv.Options{Dir: "/w",
			Files: map[string][]byte{so: nil}}).Env()
		yosys := ""
		e.Executor = wrap{golden.Executor(e.FS), func(name string,
			c env.Command,
		) (env.Result, error, bool) {
			if name != "yosys" || c.Dir == "" {
				return env.Result{}, nil, false
			}
			yosys = strings.Join(c.Args, " ")
			return env.Result{}, e.FS.WriteFile("/w/"+dir+
				"netlist.json", netlist, 0o644), true
		}}
		o := blinky(t, e)
		o.Frontend = c.fe
		rec, ds := impl.Run(context.Background(), o)
		if rec == nil {
			t.Fatalf("%s: %v", c.fe.Name(), ds)
		}
		var tools []string
		for _, x := range rec.Tools {
			tools = append(tools, x.Name)
		}
		slices.Sort(tools)
		if got := strings.Join(tools, " "); got != c.tools {
			t.Errorf("%s: tools %s", c.fe.Name(), got)
		}
		if yosys != c.yosys {
			t.Errorf("%s: yosys %s", c.fe.Name(), yosys)
		}
		if rec.Bitstream.SHA256 == "" ||
			rec.Frontend != c.fe.Name() {
			t.Errorf("%s: record %+v", c.fe.Name(), rec.Bitstream)
		}
	}
}

// TestNotes: what GoHard's synthesis says about the design is in the
// record, and nothing is without a front end that says something.
func TestNotes(t *testing.T) {
	e := world()
	e.Executor = recording(t, "blinky/golden/up5k.replay.gz").
		Executor(e.FS)
	o := blinky(t, e)
	d := diag.New(diag.SynthUnsupported, "x").At("blinky.vhd", 3, 4).
		To(3, 9)
	o.Notes = []diag.Diagnostic{d, diag.New(diag.SynthUnsupported, "y")}
	rec, ds := impl.Run(context.Background(), o)
	if rec == nil {
		t.Fatal(ds)
	}
	n := rec.Diagnostics
	if len(n) != 2 || n[0].Code != string(d.Code) ||
		n[0].Severity != "error" || n[0].Message != d.Message ||
		n[1].Span != nil || n[0].Span == nil || *n[0].Span != (impl.Span{
		Path: "blinky.vhd", Line: 3, Column: 4, EndLine: 3, EndColumn: 9,
	}) {
		t.Errorf("%+v", n)
	}
	b, err := e.FS.ReadFile(recordPath)
	if err != nil || !bytes.Contains(b, []byte(`"diagnostics"`)) {
		t.Errorf("not in the file: %v", err)
	}
}

// TestFrontendRefuses: a name that Yosys's script language would read
// as something else is refused, never passed on.
func TestFrontendRefuses(t *testing.T) {
	for _, p := range []string{"a b.vhd", "a;shell ls.vhd", "a\nb.vhd",
		`a"b.vhd`, "a#b.vhd", ""} {
		_, err := impl.VHDL{Standard: "2008", Top: "t", Plugin: true,
			Files: []impl.File{{Path: p, Library: "work"}}}.Plan("d")
		if err == nil {
			t.Errorf("path %q was accepted", p)
		}
	}
	if _, err := (impl.VHDL{Standard: "2008", Top: "t",
		Files: []impl.File{{Path: "--out=raw.vhd",
			Library: "work"}}}).Plan("d"); err == nil {
		t.Error("a file name that is an option was accepted")
	}
	if _, err := (impl.VHDL{Standard: "2008"}).Plan("d"); err == nil {
		t.Error("no files was accepted")
	}
	if _, err := (impl.VHDL{Standard: "1987",
		Files: []impl.File{{Path: "a"}}}).Plan("d"); err == nil {
		t.Error("an unknown standard was accepted")
	}
}

// TestTimingFailed: a clock below its constraint fails the run, but the
// record with the critical path is there to look at.
func TestTimingFailed(t *testing.T) {
	e := world()
	good := recording(t, "blinky/golden/up5k.replay.gz").Executor(e.FS)
	e.Executor = wrap{good, func(name string, c env.Command) (env.Result,
		error, bool,
	) {
		if name != "nextpnr-ice40" || c.Dir == "" {
			return env.Result{}, nil, false
		}
		res, err := good.Run(context.Background(), c)
		const rep = "/w/.gohard/impl/up5k/report.json"
		b, rerr := e.FS.ReadFile(rep)
		if rerr != nil {
			t.Error(rerr)
		}
		b = bytes.Replace(b, []byte(`"constraint": 12`),
			[]byte(`"constraint": 512`), 1)
		return res, errors.Join(err, e.FS.WriteFile(rep, b, 0o644)), true
	}}
	rec, ds := impl.Run(context.Background(), blinky(t, e))
	if codes(ds) != "impl/timing-failed" || ds[0].Line != 10 ||
		!strings.HasPrefix(ds[0].Message, "clock clk reaches ") {
		t.Fatalf("got %v", ds)
	}
	if rec == nil || rec.Clocks[0].Met {
		t.Error("no record of the failing clock")
	}
	if _, err := e.FS.Lstat(recordPath); err != nil {
		t.Error(err)
	}
}

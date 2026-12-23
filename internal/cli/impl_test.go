package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/impl/replay"
)

const fpgaRoot = "../../testdata/fpga"

// implWorld is a design of testdata/fpga in a simulated environment,
// where the tools replay a recording of tools/oracle; without one there
// is no tool, and count is the number of programs looked up or run.
func implWorld(t *testing.T, design, recording string) (e env.Env,
	count *int,
) {
	t.Helper()
	dir := filepath.Join(fpgaRoot, design)
	files := map[string][]byte{}
	for p, b := range readTree(t, dir) {
		if !strings.Contains(p, "/") {
			files["/w/"+p] = b
		}
	}
	e = simenv.New(simenv.Options{Files: files, Dir: "/w"}).Env()
	e.Executor = simenv.NewExecutor(nil, nil)
	if recording != "" {
		b, err := os.ReadFile(filepath.Join(dir, "golden", recording))
		if err != nil {
			t.Fatal(err)
		}
		r, err := replay.Decode(b)
		if err != nil {
			t.Fatal(err)
		}
		e.Executor = r.Executor(e.FS)
	}
	c := &counted{Executor: e.Executor}
	e.Executor = c
	return e, &c.n
}

type counted struct {
	env.Executor
	n int
}

func (c *counted) LookPath(name string) (string, error) {
	c.n++
	return c.Executor.LookPath(name)
}

func (c *counted) Run(ctx context.Context, cmd env.Command) (env.Result,
	error,
) {
	c.n++
	return c.Executor.Run(ctx, cmd)
}

func runCLI(e env.Env, args ...string) (int, string) {
	var out bytes.Buffer
	e.Transport.Stdin = simenv.NewScript(nil)
	e.Transport.Stdout, e.Transport.Stderr = &out, &out
	code := cli.Run(context.Background(), e, args)
	return code, out.String()
}

// TestImplTargets builds every target of the gohard.yaml files of
// testdata/fpga with the recorded tools. The record is the golden one
// of tools/oracle, made from the flags of corpus.yaml, byte for byte but
// for the version of GoHard and the hash of gohard.yaml: the target gives the same commands.
func TestImplTargets(t *testing.T) {
	builds := 0
	for _, design := range []string{"blinky", "mac", "rom", "tally",
		"blinky_fsm", "bram", "carry", "macc"} {
		front := []string{"--frontend", "ghdl"}
		if builds >= 11 {
			front = nil // GoHard's own, by default
		}
		src, err := os.ReadFile(filepath.Join(fpgaRoot, design,
			config.FileName))
		if err != nil {
			t.Fatal(err)
		}
		cfg, ds := config.Parse(config.FileName, src)
		if len(ds) > 0 {
			t.Fatal(ds)
		}
		for _, tg := range cfg.Targets {
			builds++
			t.Run(design+"/"+tg.Name, func(t *testing.T) {
				e, _ := implWorld(t, design, tg.Name+".replay.gz")
				if code, out := runCLI(e, append([]string{"impl",
					"--target", tg.Name}, front...)...); code != 0 {
					t.Fatalf("exit %d\n%s", code, out)
				}
				got, err := e.FS.ReadFile("/w/" + impl.Dir + "/" +
					tg.Name + "/" + impl.RecordFile)
				if err != nil {
					t.Fatal(err)
				}
				rec, err := impl.Unmarshal(got)
				if err != nil || rec.Target != tg.Name {
					t.Fatalf("target %q, %v", rec.Target, err)
				}
				rec.Gohard = "oracle"
				// The builds of tools/oracle with GHDL have no
				// gohard.yaml.
				last := len(rec.Inputs) - 1
				if rec.Inputs[last] != impl.NewInput(impl.File{
					Path: config.FileName, Data: src,
					Role: impl.RoleConfig}) {
					t.Errorf("no gohard.yaml: %v", rec.Inputs)
				}
				if front != nil {
					rec.Inputs = rec.Inputs[:last]
				}
				if got, err = impl.Marshal(rec); err != nil {
					t.Fatal(err)
				}
				want, err := os.ReadFile(filepath.Join(fpgaRoot, design,
					"golden", tg.Name+".record.json"))
				if err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got, want) {
					t.Error("the record is not the golden one")
				}
			})
		}
	}
	if builds != 18 {
		t.Errorf("%d builds", builds)
	}
}

// TestImplChecksFirst: a mistake in a target or its constraint files
// ends the run before any program is looked up.
func TestImplChecksFirst(t *testing.T) {
	const yaml = "targets:\n  a:\n    top: tally\n" +
		"    part: ice40-up5k-sg48\n    constraints: [up5k.pcf]\n"
	pcf, err := os.ReadFile(filepath.Join(fpgaRoot, "tally/up5k.pcf"))
	if err != nil {
		t.Fatal(err)
	}
	edit := func(old, repl string) string {
		if !strings.Contains(string(pcf), old) {
			t.Fatalf("no %q in up5k.pcf", old)
		}
		return strings.Replace(string(pcf), old, repl, 1)
	}
	for _, c := range []struct {
		name, yaml, pcf string
		args            []string
		code            int
		want            string // "" when the tools are looked up
	}{
		{"clean", yaml, "", nil, 2, ""},
		{"the only target by name", yaml, "", []string{"--target", "a"},
			2, ""},
		{"unknown pin", yaml, edit("clk 35", "clk 99"), nil, 1,
			"up5k.pcf:2:12: error[constraint/unknown-pin]"},
		{"port without a pin", yaml, edit("set_io rst 2\n", ""), nil, 1,
			"error[constraint/unconstrained-port]: rst has no pin in " +
				"target a"},
		{
			"port without a pin, allowed", yaml,
			edit("set_io rst 2\n", ""), []string{"--allow-unconstrained"},
			2, "",
		},
		{"wrong case", yaml, edit("rst 2", "RST 2"), nil, 1,
			"error[constraint/port-case]"},
		{"wrong case, allowed", yaml, edit("rst 2", "RST 2"),
			[]string{"--allow-unconstrained"}, 2, ""},
		{"unknown port is a warning", yaml, string(pcf) +
			"set_io nope 21\n", nil, 2, ""},
		// Another value of LANES has other ports.
		{"a generic adds a port bit", yaml, "",
			[]string{"--generic", "lanes=4"}, 1,
			"hit[3] has no pin in target a"},
		{"a generic GoHard cannot read", yaml, "",
			[]string{"--generic", "LANES=16#4#", "--frontend", "ghdl"},
			2, ""},
		{"a generic GoHard needs", yaml, "",
			[]string{"--generic", "LANES=16#4#"}, 2,
			"generic LANES: \"16#4#\" is not a value of INTEGER"},
		{"no top", strings.Replace(yaml, "top: tally", "top: tolly", 1),
			"", nil, 1, "gohard.yaml:3:10: error[constraint/unknown-top]"},
		{"--top overrides", strings.Replace(yaml, "top: tally",
			"top: tolly", 1), "", []string{"--top", "tally"}, 2, ""},
		{"no file", strings.Replace(yaml, "[up5k", "[up6k", 1), "", nil,
			2, "gohard.yaml:5:19: error[constraint/unreadable]"},
		{"--constraints overrides", strings.Replace(yaml, "[up5k",
			"[up6k", 1), "", []string{"--constraints", "up5k.pcf"}, 2, ""},
		{"flag file is checked too", "", edit("clk 35", "clk 99"),
			[]string{"--part", "up5k-sg48", "--constraints", "up5k.pcf",
				"--top", "tally"}, 1, "error[constraint/unknown-pin]"},
		{"unknown part", strings.Replace(yaml, "sg48", "tq144", 1), "",
			nil, 2, "gohard.yaml:4:11: error[constraint/unknown-part]"},
		{"another family", strings.Replace(yaml, "ice40-up5k-sg48",
			"xc7a35tcpg236-1", 1), "", nil, 2,
			"target a: \"xc7a35tcpg236-1\" is not an iCE40, ECP5 or " +
				"Gowin part"},
		{"--part overrides", strings.Replace(yaml, "ice40-up5k-sg48",
			"xc7a35tcpg236-1", 1), "", []string{"--target", "a",
			"--part", "up5k-sg48"}, 2, ""},
		{"no such target", yaml, "", []string{"--target", "b"}, 2,
			"gohard.yaml has no target b, only a"},
		{"no targets", "", "", []string{"--target", "b"}, 2,
			"gohard.yaml has no target b; without one, gohard impl " +
				"needs --part"},
		{"several targets", yaml + "  b:\n    top: tally\n" +
			"    board: icebreaker\n", "", nil, 2,
			"several targets (a, b); name one with --target"},
		{"chip of another family", yaml, "", []string{"--chip",
			"GW1N-9C"}, 2, "a chip name applies to Gowin parts only"},
		{"netlist, unknown pin", yaml, edit("clk 35", "clk 99"),
			[]string{"--netlist", "n.il"}, 1,
			"error[constraint/unknown-pin]"},
		{"netlist", yaml, "", []string{"--netlist", "n.il"}, 2, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, tools := implWorld(t, "tally", "")
			text := c.pcf
			if text == "" {
				text = string(pcf)
			}
			for n, s := range map[string]string{config.FileName: c.yaml,
				"up5k.pcf": text, "n.il": "module\n"} {
				if err := e.FS.WriteFile("/w/"+n, []byte(s),
					0o644); err != nil {
					t.Fatal(err)
				}
			}
			code, out := runCLI(e, append([]string{"impl"},
				c.args...)...)
			want := c.want
			if want == "" {
				want = "error[impl/tool-missing]"
			}
			if code != c.code || !strings.Contains(out, want) ||
				(*tools > 0) != (c.want == "") {
				t.Errorf("exit %d, %d tool uses\n%s", code, *tools, out)
			}
		})
	}
}

// TestImplBoard: a board gives the part, and an absolute path of a
// target is relative in the record.
func TestImplBoard(t *testing.T) {
	e, _ := implWorld(t, "blinky", "up5k.replay.gz")
	if err := e.FS.WriteFile("/w/gohard.yaml", []byte("targets: "+
		"{up5k: {top: blinky, board: icebreaker, "+
		"constraints: [/w/up5k.pcf]}}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := runCLI(e, "impl", "--frontend", "ghdl"); code != 0 {
		t.Fatalf("exit %d\n%s", code, out)
	}
	b, err := e.FS.ReadFile("/w/.gohard/impl/up5k/record.json")
	if err != nil || bytes.Contains(b, []byte(`"/w/`)) {
		t.Errorf("%v\n%s", err, b)
	}
}

// TestImplDefaultFolder: with --part alone the folder is the part's
// canonical name, however it is spelled.
func TestImplDefaultFolder(t *testing.T) {
	for _, part := range []string{"up5k-sg48", "iCE40UP5K-SG48",
		"ice40-up5k-sg48"} {
		e, _ := implWorld(t, "blinky", "up5k.replay.gz")
		_, out := runCLI(e, "impl", "--part", part, "--constraints",
			"up5k.pcf", "--frontend", "ghdl")
		if !strings.Contains(out, ".gohard/impl/ice40-up5k-sg48/") {
			t.Errorf("%s: %s", part, out)
		}
	}
}

// TestImplRecordPort: nextpnr crashes on a one-bit record element among
// the ports of the top, so the run ends before it.
func TestImplRecordPort(t *testing.T) {
	const vhd = `package p is
  type r is record a : bit_vector(1 downto 0); n : %s; end record;
end package;
use work.p.all;
entity top is port (c : in bit; x : in r; q : out bit); end;
architecture a of top is begin
  process (c) begin if c'event and c = '1' then q <= x.a(0); end if;
  end process;
end;
`
	for typ, want := range map[string]string{
		"bit": "r.vhd:5:33: error[impl/rejected]: nextpnr-ice40: it " +
			"crashes on the record element x[n]",
		"bit_vector(1 downto 0)": "impl/tool-missing",
	} {
		e := simenv.New(simenv.Options{Dir: "/w", Files: map[string][]byte{
			"/w/gohard.yaml": nil,
			"/w/a.pcf":       []byte("# none\n"),
			"/w/r.vhd":       []byte(fmt.Sprintf(vhd, typ)),
		}}).Env()
		e.Executor = simenv.NewExecutor(nil, nil)
		if _, out := runCLI(e, "impl", "--part", "up5k-sg48",
			"--constraints", "a.pcf", "--allow-unconstrained",
		); !strings.Contains(out, want) {
			t.Errorf("%s: %s", typ, out)
		}
	}
}

// TestImplFrontend: auto is GoHard for the parts it maps to and GHDL for
// the others; GoHard can be asked for by name only where it can.
func TestImplFrontend(t *testing.T) {
	const pins = "--allow-unconstrained"
	for _, c := range []struct{ part, front, want string }{
		{"ice40-up5k-sg48", "auto", "needs icepack, nextpnr-ice40 for"},
		{"ice40-hx1k-tq144", "", "needs icepack, nextpnr-ice40 for"},
		{"ice40-hx1k-tq144", "ghdl", "needs ghdl, icepack"},
		{"ice40-hx8k-ct256", "", "needs icepack, nextpnr-ice40 for"},
		{"ice40-lp8k-ct256", "", "needs ghdl, icepack"},
		{"ice40-lp8k-ct256", "gohard", "error[cli/usage]: --frontend " +
			"gohard builds for the iCE40 UP5K, HX1K and HX8K, not " +
			"for ice40-lp8k-ct256; use --frontend ghdl"},
		{"LFE5U-25F-6BG256C", "auto", "needs ecppack, ghdl"},
		{"ice40-up5k-sg48", "yosys", "--frontend must be one of"},
	} {
		e, _ := implWorld(t, "blinky", "")
		if err := e.FS.WriteFile("/w/none.pcf", []byte("# none\n"),
			0o644); err != nil {
			t.Fatal(err)
		}
		args := []string{"impl", "--part", c.part, pins}
		if strings.HasPrefix(c.part, "ice40") {
			args = append(args, "--constraints", "none.pcf")
		}
		if c.front != "" {
			args = append(args, "--frontend", c.front)
		}
		if code, out := runCLI(e, args...); code != 2 ||
			!strings.Contains(out, c.want) {
			t.Errorf("%s %s: exit %d\n%s", c.part, c.front, code, out)
		}
	}
}

// TestImplSynthError: what GoHard cannot synthesize ends the run at its
// place in the VHDL, before any tool, and --frontend ghdl goes on.
func TestImplSynthError(t *testing.T) {
	const vhd = `entity top is port (c : in bit; q : out bit); end;
architecture a of top is begin
  process begin
    q <= c;
    wait for 5 ns;
  end process;
end;
`
	const hint = "; --frontend ghdl builds"
	for _, c := range []struct{ part, front, want string }{
		{"up5k-sg48", "gohard", "t.vhd:5:5: error[synth/"},
		{"hx8k-ct256", "auto", "t.vhd:5:5: error[synth/"},
		{"up5k-sg48", "ghdl", "error[impl/tool-missing]"},
	} {
		part, front, want := c.part, c.front, c.want
		e := simenv.New(simenv.Options{Dir: "/w", Files: map[string][]byte{
			"/w/gohard.yaml": nil, "/w/t.vhd": []byte(vhd),
			"/w/a.pcf": []byte("# none\n"),
		}}).Env()
		e.Executor = simenv.NewExecutor(nil, nil)
		if _, out := runCLI(e, "impl", "--part", part,
			"--constraints", "a.pcf", "--allow-unconstrained",
			"--frontend", front); !strings.Contains(out, want) ||
			strings.Contains(out, hint) != (front != "ghdl") {
			t.Errorf("%s: %s", front, out)
		}
	}
}

// again plays the recorded nextpnr run also for one that gets the
// programs of an incremental build, after look has seen their data.
type again struct {
	env.Executor
	files env.FS
	runs  [][]string
	data  string
	said  string
}

func (a *again) Run(ctx context.Context, c env.Command) (env.Result,
	error,
) {
	if !strings.HasSuffix(c.Path, "nextpnr-ice40") || len(c.Args) < 2 {
		return a.Executor.Run(ctx, c)
	}
	a.runs = append(a.runs, c.Args)
	i := slices.Index(c.Args, "--pre-place")
	if i < 0 {
		return a.Executor.Run(ctx, c)
	}
	b, err := a.files.ReadFile("/w/.gohard/impl/hx1k/lock.txt")
	if err != nil {
		return env.Result{}, err
	}
	a.data = string(b)
	c.Args = slices.Delete(slices.Clone(c.Args), i, i+4)
	r, err := a.Executor.Run(ctx, c)
	r.Stdout = append([]byte(a.said), r.Stdout...)
	return r, err
}

// TestImplIncrementalNative: GoHard's netlists have what an incremental
// build goes on from, and the routed design passes the checks of the
// wires. After a build with the other front end it is a full one.
func TestImplIncrementalNative(t *testing.T) {
	const record = "/w/.gohard/impl/hx1k/record.json"
	e, _ := implWorld(t, "carry", "hx1k.replay.gz")
	a := &again{Executor: e.Executor, files: e.FS, said: "gohard: kept " +
		"9 of 9 cells, 0 pinned, 0.10 s\ngohard: kept 5 of 5 arcs, 5 " +
		"nets whole, 0 in part, 0.20 s\n"}
	e.Executor = a
	build := func(more ...string) *impl.Record {
		t.Helper()
		if code, out := runCLI(e, append([]string{"impl", "--target",
			"hx1k"}, more...)...); code != 0 {
			t.Fatalf("exit %d\n%s", code, out)
		}
		b, err := e.FS.ReadFile(record)
		if err != nil {
			t.Fatal(err)
		}
		rec, err := impl.Unmarshal(b)
		if err != nil {
			t.Fatal(err)
		}
		return rec
	}
	first := build()
	rec := build("--incremental")
	if i := rec.Incremental; rec.Frontend != "gohard" || i == nil ||
		i.Full != "" || i.CellsKept != 9 || i.ArcsKept != 5 ||
		i.Base != first.PlacedSHA256 {
		t.Errorf("%s: got %+v", rec.Frontend, i)
	}
	// Registers, carries and wires of the placed netlist.
	for _, want := range []string{"c\t$cell$dff$m_DFFLC\t",
		"$cell$carry$", "/lutff_"} {
		if !strings.Contains(a.data, want) {
			t.Errorf("lock.txt has no %q:\n%.500s", want, a.data)
		}
	}
	b, err := e.FS.ReadFile(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := e.FS.WriteFile(record, bytes.Replace(b,
		[]byte(`"frontend": "gohard"`), []byte(`"frontend": "ghdl"`),
		1), 0o644); err != nil {
		t.Fatal(err)
	}
	a.runs = nil
	rec = build("--incremental")
	if i := rec.Incremental; i == nil || i.Full !=
		"the build before is of the front end ghdl" ||
		len(a.runs) != 1 || slices.Contains(a.runs[0], "--pre-place") {
		t.Errorf("got %+v, ran %q", i, a.runs)
	}
}

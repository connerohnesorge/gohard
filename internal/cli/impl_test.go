package cli_test

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	for _, design := range []string{"blinky", "mac", "rom", "tally"} {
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
				if code, out := runCLI(e, "impl", "--target",
					tg.Name); code != 0 {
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
				// The builds of tools/oracle have no gohard.yaml.
				last := len(rec.Inputs) - 1
				if rec.Inputs[last] != impl.NewInput(impl.File{
					Path: config.FileName, Data: src,
					Role: impl.RoleConfig}) {
					t.Errorf("no gohard.yaml: %v", rec.Inputs)
				}
				rec.Inputs = rec.Inputs[:last]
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
	if builds != 11 {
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
	edit := func(old, new string) string {
		if !strings.Contains(string(pcf), old) {
			t.Fatalf("no %q in up5k.pcf", old)
		}
		return strings.Replace(string(pcf), old, new, 1)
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
			[]string{"--generic", "LANES=16#4#"}, 2, ""},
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
	if code, out := runCLI(e, "impl"); code != 0 {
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
			"up5k.pcf")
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

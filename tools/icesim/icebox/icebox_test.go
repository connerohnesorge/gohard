package icebox

import (
	"context"
	"os"
	"path"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
)

func file(t testing.TB, name string) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/" + name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func macInput(t testing.TB) Input {
	return Input{Verilog: file(t, "mac.v"), Config: file(t, "mac.asc"),
		ChipDB: file(t, "chipdb-5k.txt"), Package: "sg48",
		Pins: Pins(file(t, "mac.pcf"))}
}

// TestModelMAC: icebox_vlog leaves the DSP block of the bitstream out;
// the model has it with the configuration Yosys gave it.
func TestModelMAC(t *testing.T) {
	in := macInput(t)
	raw, err := fixRegs(in.Verilog)
	if err != nil {
		t.Fatal(err)
	}
	if len(undriven(raw)) == 0 {
		t.Error("the DSP outputs should be undriven in the raw model")
	}
	out, err := Model(in)
	if err != nil {
		t.Fatal(err)
	}
	s := string(out)
	for _, want := range []string{"SB_MAC16 #(", ".A_REG(1'b1)",
		".B_REG(1'b1)", ".C_REG(1'b0)", ".A_SIGNED(1'b1)",
		".TOPOUTPUT_SELECT(2'b01)", ".TOPADDSUB_LOWERINPUT(2'b10)",
		".TOPADDSUB_CARRYSELECT(2'b11)", ".NEG_TRIGGER(1'b0)",
		".CLK(clk )", ".CE(1'b1)"} {
		if !strings.Contains(s, want) {
			t.Errorf("the model lacks %s", want)
		}
	}
	if n := strings.Count(s, "SB_MAC16"); n != 1 {
		t.Errorf("%d DSP blocks, want the one in use", n)
	}
}

// TestModelRefuses: a block that is not modelled is an error, not X.
func TestModelRefuses(t *testing.T) {
	in := macInput(t)
	in.ChipDB = nil
	if _, err := Model(in); err == nil ||
		!strings.Contains(err.Error(), "nothing drives") {
		t.Errorf("undriven wires: %v", err)
	}
	for _, v := range []string{"", "\nmodule m (input a", "\nmodule " +
		"m (input a);\n"} {
		if _, err := Model(Input{Verilog: []byte(v)}); err == nil {
			t.Errorf("%q was accepted", v)
		}
	}
	if _, err := Model(Input{Verilog: []byte("\nmodule m (input a);\n" +
		"SB_PLL40_CORE p (.REFERENCECLK(a));\nendmodule\n")}); err ==
		nil {
		t.Error("a PLL was accepted")
	}
}

func TestFixRegs(t *testing.T) {
	const in = `// x

module chip (input clk, input \d[1] , output q0, output \q[0] , output q);
wire \d[1] ;
reg q0 = 0;
reg \q[0] = 0 ;
wire \q[1] ;
reg n1 = 0, q = 0;
assign q = \d[1] ;
endmodule
`
	const want = `// x

module chip (input clk, input \d[1] , output reg q0, output reg \q[0] ,` +
		` output reg q);

initial q0 = 0;
initial \q[0] = 0;
wire \q[1] ;
reg n1 = 0;
initial q = 0;
assign q = \d[1] ;
endmodule
`
	if got, err := fixRegs([]byte(in)); err != nil ||
		string(got) != want {
		t.Errorf("%v\n%s", err, got)
	}
}

func TestPins(t *testing.T) {
	got := Pins([]byte("# c\nset_io -nowarn a[0] 12 # d\n" +
		"set_io --warn-no-port -pullup yes b 3\nset_frequency b 4\n" +
		"set_io x\n"))
	if len(got) != 2 || got["12"] != "a[0]" || got["3"] != "b" {
		t.Errorf("got %v", got)
	}
}

func TestDatabase(t *testing.T) {
	for dev, want := range map[string]string{"up5k": "5k", "up3k": "5k",
		"hx1k": "1k", "lp384": "384", "hx4k": "8k", "u4k": "u4k",
		"25k": ""} {
		if got, _ := Database(dev); got != want {
			t.Errorf("%s: %q, want %q", dev, got, want)
		}
	}
}

const vectors = `# a counter
clock clk
in rst d:2
out q:2 done
1 00 | -- -
0 10 | 00 1  # comment
`

func TestVectors(t *testing.T) {
	v, err := ParseVectors([]byte(vectors))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(append(v.In, v.Out...), " "); v.Clock !=
		"clk" || got != "rst d[1] d[0] q[1] q[0] done" ||
		len(v.Rows) != 2 || v.Rows[1] != (Row{"010", "001"}) {
		t.Errorf("%+v", v)
	}
	b := string(v.Bench("top"))
	for _, want := range []string{"top dut (\n  .clk(clk)",
		`.\d[1] (in[1])`, ".done(out[0])",
		"in = 3'b010; want = 3'b001; care = 3'b111;",
		"in = 3'b100; want = 3'b000; care = 3'b000;"} {
		if !strings.Contains(b, want) {
			t.Errorf("the bench lacks %q", want)
		}
	}
	for _, bad := range []string{"", "clock c\nout q\n",
		"clock c\nclock d\nout q\n| 0\n", "clock c\nin a\nout q\n0 0\n",
		"clock c\nin a\nout q\n00 | 0\n", "clock c\nin a\nout q\n0 | 2\n",
		"clock c\nin a\n0 |\n", "clock c\nout q\n| 1\nin a\n",
		"clock c\nout q;x\n| 0\n", "clock c\nout q:0\n|\n",
		"clock c\nout q:99999999999\n|\n", "out q\n| 0\n",
		"clock c\nout q r\n| 0-\n| 1-\n", "clock c);\nout q\n| 0\n"} {
		if _, err := ParseVectors([]byte(bad)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// world is an environment whose programs do nothing but answer.
func world(t *testing.T, vvp string, exit map[string]int) env.Env {
	e := simenv.New(simenv.Options{Dir: "/w", Files: map[string][]byte{
		"/t/share/icebox/chipdb-5k.txt":    file(t, "chipdb-5k.txt"),
		"/t/share/yosys/ice40/cells_sim.v": []byte("// cells\n"),
	}}).Env()
	ps := map[string]simenv.Program{}
	for _, n := range []string{"iceunpack", "icebox_vlog", "iverilog",
		"vvp", "yosys"} {
		ps["/t/bin/"+n] = func(_ context.Context, c env.Command) (
			env.Result, error,
		) {
			res := env.Result{ExitCode: exit[path.Base(c.Path)],
				Stderr: []byte("why\n")}
			switch path.Base(c.Path) {
			case "iceunpack":
				return res, e.FS.WriteFile("/w/in.asc",
					file(t, "mac.asc"), 0o644)
			case "icebox_vlog":
				res.Stdout = file(t, "mac.v")
			case "vvp":
				res.Stdout = []byte(vvp)
			}
			return res, nil
		}
	}
	e.Executor = simenv.NewExecutor([]string{"/t/bin"}, ps)
	return e
}

func TestRun(t *testing.T) {
	v, err := ParseVectors([]byte("clock clk\nout q:16\n| " +
		strings.Repeat("0", 16) + "\n| 01" + strings.Repeat("-", 14) +
		"\n"))
	if err != nil {
		t.Fatal(err)
	}
	job := Job{Dir: "/w", PCF: file(t, "mac.pcf"), Device: "5k",
		Package: "sg48", Top: "mac", Vectors: v}
	ctx := context.Background()
	const bad = "mismatch: cycle 1 q[1] is 0, want 1\n" +
		"icesim: 2 cycles, 1 mismatches\n"
	res, err := Run(ctx, world(t, bad, nil), job)
	if err != nil || res.Cycles != 2 || res.Mismatches != 1 ||
		len(res.Report) != 1 {
		t.Errorf("%+v, %v", res, err)
	}
	for name, e := range map[string]env.Env{
		"stops early": world(t, "icesim: 1 cycles, 0 mismatches\n", nil),
		"no summary":  world(t, "", nil),
		"why":         world(t, bad, map[string]int{"iverilog": 1}),
	} {
		if _, err := Run(ctx, e, job); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	// An output nobody looks at is no pass.
	short := job
	short.Vectors, err = ParseVectors([]byte("clock clk\nout q:2\n" +
		"| 01\n| 11\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Run(ctx, world(t, bad, nil), short); err == nil ||
		!strings.Contains(err.Error(), "do not name the output q[") {
		t.Errorf("outputs left out: %v", err)
	}
	e := world(t, bad, nil)
	e.Executor = simenv.NewExecutor(nil, nil)
	if _, err := Run(ctx, e, job); err == nil ||
		!strings.Contains(err.Error(), "not found on PATH") {
		t.Errorf("no tools: %v", err)
	}
}

func FuzzVectors(f *testing.F) {
	f.Add([]byte(vectors))
	f.Fuzz(func(t *testing.T, b []byte) {
		if v, err := ParseVectors(b); err == nil {
			v.Bench("top")
		}
	})
}

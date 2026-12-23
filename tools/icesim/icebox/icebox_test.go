package icebox

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path"
	"slices"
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
	t.Helper()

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
	for _, want := range []string{"top dut (\n  .clk(clk[g])",
		`.\d[1] (in[g][1])`, ".done(outs[g][0])",
		"RUNS = 1, ROWS = 2, NI = 3, NO = 3;", "0: start(0, 2);"} {
		if !strings.Contains(b, want) {
			t.Errorf("the bench lacks %q", want)
		}
	}
	if got := string(v.RowBits()); got != "100_000_000\n"+
		"010_001_111\n" {
		t.Errorf("rows:\n%s", got)
	}
	for _, bad := range []string{"", "clock c\nout q\n",
		"clock c\nout q\n| 0\nrun\n", "clock c\nout q\nrun 2\n| 0\n",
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
	t.Helper()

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
			cycles := 0
			if i := strings.Index(vvp, "icesim: "); i >= 0 {
				_, _ = fmt.Sscanf(vvp[i:], "icesim: %d", &cycles)
			}
			switch path.Base(c.Path) {
			case "iceunpack":
				return res, e.FS.WriteFile("/w/in.asc",
					file(t, "mac.asc"), 0o644)
			case "icebox_vlog":
				res.Stdout = file(t, "mac.v")
			case "vvp":
				res.Stdout = []byte(vvp)
				return res, e.FS.WriteFile("/w/"+OutFile, []byte(
					strings.Repeat("0x\n", cycles)), 0o644)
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
		len(res.Report) != 1 || len(res.Out) != 2 || res.Out[1] != "0x" {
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

// TestRuns: each run has a copy of the design of its own.
func TestRuns(t *testing.T) {
	v, err := ParseVectors([]byte("clock c\nin a\nout q\nrun\n0 | 1\n" +
		"1 | -\nrun\n0 | 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(v.Runs, []int{0, 2}) {
		t.Errorf("runs at %v", v.Runs)
	}
	b := string(v.Bench("top"))
	for _, want := range []string{"RUNS = 2, ROWS = 3,",
		"0: start(0, 2);", "1: start(2, 1);"} {
		if !strings.Contains(b, want) {
			t.Errorf("the bench lacks %q", want)
		}
	}
	if _, err := ParseVectors([]byte("clock c\nout q\n" +
		strings.Repeat("run\n| 1\n", maxRuns+1))); err == nil {
		t.Error("too many runs were accepted")
	}
}

// TestAsyncStart: the model looks at an asynchronous reset once at the
// start, not only at its edge.
func TestAsyncStart(t *testing.T) {
	got := string(asyncStart([]byte("/* FF 9 */ always @(posedge clk, " +
		"posedge n1) if (n1) \\r[0] <= 1'b1; else if (1'b1) \\r[0] <= " +
		"n8;\n/* FF */ always @(negedge clk) if (1'b1) n7 <= n9;\n" +
		"always @(negedge clk, posedge a) if (a) s <= 1'b0; else if " +
		"(n) s <= d;\n")))
	if got != "initial #0 if (n1 === 1'b1) \\r[0] <= 1'b1;\n"+
		"initial #0 if (a === 1'b1) s <= 1'b0;\n" {
		t.Error(got)
	}
}

func TestText(t *testing.T) {
	v := &Vectors{Out: []string{"led", "tx"}}
	send := func(text string, stop byte) (rows []string) {
		bit := func(b byte) {
			for range 4 {
				rows = append(rows, "0"+string(b))
			}
		}
		bit('1')
		for _, c := range []byte(text) {
			bit('0')
			for i := range 8 {
				bit('0' + c>>i&1)
			}
			bit(stop)
		}
		bit('1')
		return rows
	}
	all := send("Hi\r\x00\xff", '1')
	if got, err := v.Text(all, "tx", 4); err != nil ||
		got != "Hi\r\x00\xff" {
		t.Errorf("%q, %v", got, err)
	}
	// The last character is cut off.
	if got, err := v.Text(all[:len(all)-12], "tx", 4); err != nil ||
		got != "Hi\r\x00" {
		t.Errorf("%q, %v", got, err)
	}
	if _, err := v.Text(send("a", '0'), "tx", 4); err == nil {
		t.Error("a character without a stop bit was accepted")
	}
	all[6] = "0x"
	if _, err := v.Text(all, "tx", 4); err == nil {
		t.Error("an unknown bit was accepted")
	}
	for _, p := range []string{"rx", "tx"} {
		if _, err := v.Text(all, p, 0); err == nil {
			t.Errorf("%s with no clocks was accepted", p)
		}
	}
	v.Rows = []Row{{Out: "1-"}}
	if got := v.Wanted(); len(got) != 1 || got[0] != "1-" {
		t.Errorf("wanted %v", got)
	}
}

// tiles is a text bitstream with two LUTs, a block RAM in use and one
// that is not; tilesModel is what icebox_vlog says about it.
var tiles = func() string {
	row := strings.Repeat("0", 36) + "10000001" + "0011110000"
	return ".device 1k\n\n.logic_tile 1 2\n" +
		strings.Repeat(row+"\n", 16) + "\n.ram_data 3 1\n" +
		strings.Repeat(strings.Repeat("0a", 32)+"\n", 16) +
		"\n.ram_data 3 3\n" + strings.Repeat(strings.Repeat("0", 64)+
		"\n", 16) + "\n"
}()

const tilesModel = `module t (input a, output q, output reg r);
wire n1;
wire n2;
// (1, 2, 'lutff_7/out')
assign n1 = /* LUT    1  2  0 */ !a;
assign n2 = /* LUT    1  2  3 */ 1'b0;
assign n3 = n2;
assign q = n1;
/* FF  1  2  7 */ always @(posedge c) if (1'b1) r <= n4;
assign n4 = /* LUT    1  2  7 */ a;
// RAM TILE 3 1
SB_RAM40_4K ram ();
endmodule
`

// TestFaults: a fault is made of what the model has and something reads,
// and changes only that.
func TestFaults(t *testing.T) {
	fs, err := Faults([]byte(tiles), nil, []byte(tilesModel))
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, f := range fs {
		names = append(names, f.Name)
	}
	if got := strings.Join(names, ", "); got !=
		"lut 1 2 0, lut 1 2 7, ram 3 1" {
		t.Fatal(got)
	}
	was := strings.Split(tiles, "\n")
	for i, want := range []map[int]string{
		{3: "01111110", 4: "01111110"}, {17: "01111110", 18: "01111110"},
		nil,
	} {
		now := strings.Split(string(fs[i].Apply([]byte(tiles))), "\n")
		for k := range was {
			old := was[k]
			if w := want[k]; w != "" {
				old = old[:36] + w + old[44:]
			}
			if i == 2 && k > 20 && k < 37 {
				old = strings.Repeat("f5", 32)
			}
			if now[k] != old {
				t.Errorf("%s: line %d is %s, want %s", names[i], k,
					now[k], old)
			}
		}
	}
	mac, err := Faults(file(t, "mac.asc"), file(t, "chipdb-5k.txt"),
		file(t, "mac.v"))
	if err != nil {
		t.Fatal(err)
	}
	names = nil
	for _, f := range mac {
		names = append(names, f.Name)
		if bytes.Equal(f.Apply(file(t, "mac.asc")), file(t, "mac.asc")) {
			t.Errorf("%s changes nothing", f.Name)
		}
	}
	if len(mac) == 0 || !strings.HasPrefix(names[0], "dsp 0 5 ") {
		t.Errorf("faults of a DSP block: %v", names)
	}
	for _, bad := range []string{
		".logic_tile 1 2\n01\n01\n", ".ram_data 3 1\n01\n",
	} {
		if _, err := Faults([]byte(bad), nil,
			[]byte(tilesModel)); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

// TestRunFaults: a fault that no output shows is reported by name.
func TestRunFaults(t *testing.T) {
	v, err := ParseVectors([]byte("clock clk\nout q:16\n| " +
		strings.Repeat("0", 16) + "\n"))
	if err != nil {
		t.Fatal(err)
	}
	j := Job{Dir: "/w", PCF: file(t, "mac.pcf"), Device: "5k",
		Package: "sg48", Top: "mac", Vectors: v}
	ctx := context.Background()
	for mismatches, missed := range map[int]int{0: 3, 1: 0} {
		in, err := RunFaults(ctx, world(t, fmt.Sprintf("icesim: 1 "+
			"cycles, %d mismatches\n", mismatches), nil), j, 3)
		if err != nil || in.All != 3 || len(in.Missed) != missed {
			t.Errorf("%+v, %v", in, err)
		}
	}
	if _, err := RunFaults(ctx, world(t, "", nil), j, 3); err == nil {
		t.Error("no error")
	}
}

func FuzzFaults(f *testing.F) {
	f.Add([]byte(tiles), []byte(tilesModel))
	f.Fuzz(func(_ *testing.T, asc, model []byte) {
		fs, _ := Faults(asc, nil, model)
		for _, x := range fs {
			x.Apply(asc)
		}
	})
}

func FuzzVectors(f *testing.F) {
	f.Add([]byte(vectors))
	f.Fuzz(func(_ *testing.T, b []byte) {
		if v, err := ParseVectors(b); err == nil {
			v.Bench("top")
		}
	})
}

// TestConstant: an input that never changes and an output of which only
// one value is compared are named.
func TestConstant(t *testing.T) {
	v, err := ParseVectors([]byte("clock c\nin a:2 b\nout q:2\n" +
		"01 0 | 1-\n00 0 | 00\n01 0 | 10\n"))
	if err != nil {
		t.Fatal(err)
	}
	if got := v.Constant(); !slices.Equal(got,
		[]string{"a[1]", "b", "q[0]"}) {
		t.Errorf("%v", got)
	}
}

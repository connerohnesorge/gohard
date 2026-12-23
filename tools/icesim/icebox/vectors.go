package icebox

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Vectors are the stimulus of a design with one clock and what its
// outputs must be, one row for each cycle. The text form is
//
//	# comment
//	clock clk
//	in rst hit:3
//	out total:6 ready
//	1 000 | ------ -
//	0 101 | 000000 0
//
// name:N is the vector name[N-1] to name[0], most significant bit
// first, as the netlist names its ports: synthesis counts every vector
// from 0 and makes one of a single element a scalar. The inputs of a
// row are applied after the clock has fallen; the outputs are compared
// just before the rising edge that ends the cycle, so they show the
// state the earlier rows made. "-" is not compared, but some row must
// compare each output, or a design that does nothing would pass. Spaces
// between bits mean nothing. A line "run" starts again: the rows below
// it go to a copy of the design that was just configured.
type Vectors struct {
	Clock string
	// In and Out are the single port bits, in row order.
	In, Out []string
	Rows    []Row
	// Runs are the first rows of the runs, 0 first.
	Runs []int
}

// Row is one cycle: a '0' or '1' for each input and a '0', '1' or '-'
// for each output.
type Row struct{ In, Out string }

var portName = regexp.MustCompile(`^([A-Za-z]\w*(?:\[\w+\])*)(?::(\d+))?$`)

// ParseVectors reads the text form.
func ParseVectors(data []byte) (*Vectors, error) {
	v := &Vectors{Runs: []int{0}}
	n := 0
	bad := func(why string) error {
		return fmt.Errorf("line %d: %s", n, why)
	}
	for line := range strings.Lines(string(data)) {
		n++
		line, _, _ = strings.Cut(line, "#")
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		switch f[0] {
		case "clock":
			if len(f) != 2 || v.Clock != "" ||
				portName.FindString(f[1]) == "" {
				return nil, bad("want one clock")
			}
			v.Clock = f[1]
		case "run":
			if len(f) != 1 {
				return nil, bad("want run alone")
			}
			if at := len(v.Rows); at > v.Runs[len(v.Runs)-1] {
				v.Runs = append(v.Runs, at)
			}
		case "in", "out":
			if len(v.Rows) > 0 {
				return nil, bad("ports after the first row")
			}
			ports, err := portBits(f[1:])
			if err != nil {
				return nil, bad(err.Error())
			}
			if f[0] == "in" {
				v.In = append(v.In, ports...)
			} else {
				v.Out = append(v.Out, ports...)
			}
		default:
			in, out, ok := strings.Cut(strings.Join(f, ""), "|")
			switch {
			case !ok:
				return nil, bad("want inputs | outputs")
			case len(in) != len(v.In) || strings.Trim(in, "01") != "":
				return nil, bad(fmt.Sprintf("want %d input bits",
					len(v.In)))
			case len(out) != len(v.Out) ||
				strings.Trim(out, "01-") != "":
				return nil, bad(fmt.Sprintf("want %d output bits",
					len(v.Out)))
			}
			v.Rows = append(v.Rows, Row{in, out})
		}
	}
	switch {
	case v.Clock == "":
		return nil, errors.New("no clock line")
	case len(v.Out) == 0:
		return nil, errors.New("no out line")
	case len(v.Rows) == 0:
		return nil, errors.New("no rows")
	}
	if n := len(v.Runs); n > maxRuns || v.Runs[n-1] == len(v.Rows) {
		return nil, fmt.Errorf("the last run is empty, or there are "+
			"more than %d", maxRuns)
	}
	for i, p := range v.Out {
		if !slices.ContainsFunc(v.Rows, func(r Row) bool {
			return r.Out[i] != '-'
		}) {
			return nil, fmt.Errorf("no row compares output %s", p)
		}
	}
	return v, nil
}

// Constant lists the inputs that have one value in all rows and the
// outputs of which only one is compared: nothing is known of what
// depends on them.
func (v *Vectors) Constant() []string {
	var out []string
	add := func(ports []string, bits func(Row) string) {
		for i, p := range ports {
			has := func(b byte) bool {
				return slices.ContainsFunc(v.Rows, func(r Row) bool {
					return bits(r)[i] == b
				})
			}
			if !has('0') || !has('1') {
				out = append(out, p)
			}
		}
	}
	add(v.In, func(r Row) string { return r.In })
	add(v.Out, func(r Row) string { return r.Out })
	return out
}

var outputPort = regexp.MustCompile(`\boutput (?:reg )?\\?([^\s,)]+)`)

// covers reports an output of the module in model that v does not name:
// a verdict must not leave a port out without a word.
func (v *Vectors) covers(model []byte) error {
	_, head, _ := bytes.Cut(model, []byte("\nmodule "))
	head, _, _ = bytes.Cut(head, []byte(");"))
	for _, m := range outputPort.FindAllSubmatch(head, -1) {
		if p := string(m[1]); !slices.Contains(v.Out, p) {
			return fmt.Errorf("the vectors do not name the output %s",
				p)
		}
	}
	return nil
}

func portBits(words []string) ([]string, error) {
	var out []string
	for _, w := range words {
		m := portName.FindStringSubmatch(w)
		if m == nil {
			return nil, fmt.Errorf("%q is not a port", w)
		}
		if m[2] == "" {
			out = append(out, m[1])
			continue
		}
		var width int
		if _, err := fmt.Sscan(m[2], &width); err != nil || width < 1 ||
			width > 4096 {
			return nil, fmt.Errorf("%q has a bad width", w)
		}
		for i := width - 1; i >= 0; i-- {
			out = append(out, fmt.Sprintf("%s[%d]", m[1], i))
		}
	}
	return out, nil
}

// maxReports bounds the mismatches the bench prints one by one.
const maxReports = 20

// maxRuns bounds the copies of the design in the bench.
const maxRuns = 1000

// RowsFile is the file the bench reads the rows from, OutFile the one
// it writes what the outputs were to, a line of bits for each row.
const (
	RowsFile = "rows.txt"
	OutFile  = "out.txt"
)

// RowBits is the text of RowsFile: the inputs, the wanted outputs and
// which of them count.
func (v *Vectors) RowBits() []byte {
	var b strings.Builder
	want := strings.NewReplacer("-", "0")
	care := strings.NewReplacer("0", "1", "-", "0")
	for _, r := range v.Rows {
		in := r.In
		if in == "" {
			in = "0"
		}
		fmt.Fprintf(&b, "%s_%s_%s\n", in, want.Replace(r.Out),
			care.Replace(r.Out))
	}
	return []byte(b.String())
}

// Bench is a Verilog testbench, module icesim_tb, that applies v to the
// module top, with the rows in RowsFile. It prints a line for each wrong
// bit and, at the end, "icesim: N cycles, M mismatches".
//
// Each run has a copy of top. Its inputs are unknown until the run
// begins, so that a reset that is active from the start is an edge to
// the always blocks of the model.
func (v *Vectors) Bench(top string) []byte {
	var b strings.Builder
	ni, no := max(len(v.In), 1), len(v.Out)
	fmt.Fprintf(&b, "module icesim_tb;\n"+
		"localparam RUNS = %d, ROWS = %d, NI = %d, NO = %d;\n",
		len(v.Runs), len(v.Rows), ni, no)
	b.WriteString(`reg [NI+2*NO-1:0] rows [0:ROWS-1];
reg [RUNS-1:0] clk = 0;
reg [NI-1:0] in [0:RUNS-1];
wire [NO-1:0] outs [0:RUNS-1];
wire [NO-1:0] out;
reg [NO-1:0] want, care;
integer run = 0, row, last, cycles = 0, bad = 0, file;
assign out = outs[run];
genvar g;
generate for (g = 0; g < RUNS; g = g + 1) begin : copy
`)
	fmt.Fprintf(&b, "%s dut (\n  .%s(clk[g])", top, id(v.Clock))
	for i, p := range v.In {
		fmt.Fprintf(&b, ",\n  .%s(in[g][%d])", id(p), ni-1-i)
	}
	for i, p := range v.Out {
		fmt.Fprintf(&b, ",\n  .%s(outs[g][%d])", id(p), no-1-i)
	}
	b.WriteString("\n);\nend endgenerate\n")
	b.WriteString("task fail(input integer i, input [8*64-1:0] name);\n" +
		"  begin\n    bad = bad + 1;\n" +
		fmt.Sprintf("    if (bad <= %d)\n", maxReports) +
		"      $display(\"mismatch: cycle %0d %0s is %b, want %b\",\n" +
		"        cycles, name, out[i], want[i]);\n  end\nendtask\n")
	b.WriteString("task check;\n  begin\n")
	for i, p := range v.Out {
		fmt.Fprintf(&b, "    if (care[%d] && out[%d] !== want[%d]) "+
			"fail(%d, \"%s\");\n", no-1-i, no-1-i, no-1-i, no-1-i, p)
	}
	b.WriteString("  end\nendtask\n" +
		"task start(input integer first, input integer rows);\n" +
		"  begin row = first; last = first + rows; end\nendtask\n")
	fmt.Fprintf(&b, `initial begin
  $readmemb("%s", rows);
  file = $fopen("%s", "w");
  #1;
  for (run = 0; run < RUNS; run = run + 1) begin
    case (run)
`, RowsFile, OutFile)
	for i, first := range v.Runs {
		end := len(v.Rows)
		if i+1 < len(v.Runs) {
			end = v.Runs[i+1]
		}
		fmt.Fprintf(&b, "      %d: start(%d, %d);\n", i, first, end-first)
	}
	b.WriteString(`    endcase
    for (; row < last; row = row + 1) begin
      {in[run], want, care} = rows[row];
      #4 check;
      $fdisplay(file, "%b", out);
      #1 clk[run] = 1;
      #5 clk[run] = 0;
      #1 cycles = cycles + 1;
    end
  end
  $fclose(file);
  $display("icesim: %0d cycles, %0d mismatches", cycles, bad);
  $finish;
end
endmodule
`)
	return []byte(b.String())
}

// id is a port name as a Verilog identifier.
func id(name string) string {
	if strings.ContainsAny(name, "[]") {
		return `\` + name + " "
	}
	return name
}

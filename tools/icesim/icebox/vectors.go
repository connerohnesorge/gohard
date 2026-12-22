package icebox

import (
	"bytes"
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
// between bits mean nothing.
type Vectors struct {
	Clock string
	// In and Out are the single port bits, in row order.
	In, Out []string
	Rows    []Row
}

// Row is one cycle: a '0' or '1' for each input and a '0', '1' or '-'
// for each output.
type Row struct{ In, Out string }

var portName = regexp.MustCompile(`^([A-Za-z]\w*(?:\[\w+\])*)(?::(\d+))?$`)

// ParseVectors reads the text form.
func ParseVectors(data []byte) (*Vectors, error) {
	v := &Vectors{}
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
		return nil, fmt.Errorf("no clock line")
	case len(v.Out) == 0:
		return nil, fmt.Errorf("no out line")
	case len(v.Rows) == 0:
		return nil, fmt.Errorf("no rows")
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

// Bench is a Verilog testbench, module icesim_tb, that applies v to the
// module top. It prints a line for each wrong bit and, at the end,
// "icesim: N cycles, M mismatches".
func (v *Vectors) Bench(top string) []byte {
	var b strings.Builder
	ni, no := len(v.In), len(v.Out)
	fmt.Fprintf(&b, "module icesim_tb;\nreg clk = 0;\n"+
		"reg [%d:0] in = 0;\nwire [%d:0] out;\n"+
		"reg [%d:0] want, care;\ninteger cycles = 0, bad = 0;\n",
		max(ni-1, 0), no-1, no-1)
	fmt.Fprintf(&b, "%s dut (\n  .%s(clk)", top, id(v.Clock))
	for i, p := range v.In {
		fmt.Fprintf(&b, ",\n  .%s(in[%d])", id(p), ni-1-i)
	}
	for i, p := range v.Out {
		fmt.Fprintf(&b, ",\n  .%s(out[%d])", id(p), no-1-i)
	}
	b.WriteString("\n);\n")
	b.WriteString("task fail(input integer i, input [8*64-1:0] name);\n" +
		"  begin\n    bad = bad + 1;\n" +
		fmt.Sprintf("    if (bad <= %d)\n", maxReports) +
		"      $display(\"mismatch: cycle %0d %0s is %b, want %b\",\n" +
		"        cycles, name, out[i], want[i]);\n  end\nendtask\n")
	b.WriteString("task cycle;\n  begin\n    #4;\n")
	for i, p := range v.Out {
		fmt.Fprintf(&b, "    if (care[%d] && out[%d] !== want[%d]) "+
			"fail(%d, \"%s\");\n", no-1-i, no-1-i, no-1-i, no-1-i, p)
	}
	b.WriteString("    #1 clk = 1; #5 clk = 0; #1;\n" +
		"    cycles = cycles + 1;\n  end\nendtask\ninitial begin\n")
	for _, r := range v.Rows {
		in := r.In
		if in == "" {
			in = "0"
		}
		care := strings.NewReplacer("0", "1", "-", "0").Replace(r.Out)
		fmt.Fprintf(&b, "  in = %d'b%s; want = %d'b%s; care = %d'b%s; "+
			"cycle;\n", max(ni, 1), in, no,
			strings.ReplaceAll(r.Out, "-", "0"), no, care)
	}
	b.WriteString("  $display(\"icesim: %0d cycles, %0d mismatches\", " +
		"cycles, bad);\n  $finish;\nend\nendmodule\n")
	return []byte(b.String())
}

// id is a port name as a Verilog identifier.
func id(name string) string {
	if strings.ContainsAny(name, "[]") {
		return `\` + name + " "
	}
	return name
}

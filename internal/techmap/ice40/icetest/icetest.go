// Package icetest drives the models of the iCE40 cells and the Verilog
// of Yosys's cells_sim.v with the same inputs (#99). tools/oracle
// records what Icarus Verilog makes of them, and the tests of package
// ice40 compare the models with the recording.
package icetest

import (
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/techmap/ice40"
)

// A Case is one cell with its parameters and what its inputs are at
// every step. Clocks change in steps of their own: what a simulator
// makes of data that changes with the clock is not the question.
type Case struct {
	Name   string
	Of     string
	Params []rtl.Param
	In     []string // input ports in the order of the cell
	Steps  [][]rtl.Const
}

func bitsParam(name string, c rtl.Const) rtl.Param {
	return rtl.Param{Name: name, Kind: rtl.ParamBits, Bits: c}
}

// Cases returns all cases, always the same.
func Cases() []Case {
	var out []Case
	add := func(steps int, of string, ps ...rtl.Param) {
		c := Case{
			Name: fmt.Sprintf("%s/%d", of, len(out)), Of: of, Params: ps,
		}
		c.fill(steps)
		out = append(out, c)
	}
	r := rtltest.NewRand(99)
	for range 6 {
		add(32, "SB_LUT4", bitsParam("LUT_INIT", r.Const(16, "01")))
	}
	add(16, "SB_CARRY")
	add(8, "SB_GB")
	for _, t := range []rtl.Const{"000001", "011001", "101001"} {
		add(16, "SB_IO", bitsParam("PIN_TYPE", t))
	}
	for _, n := range ice40.Names() {
		if strings.HasPrefix(n, "SB_DFF") {
			add(40, n)
		}
	}
	for i, k := range []string{"", "NR", "NW", "NRNW", ""} {
		for mode := range 4 {
			ps := []rtl.Param{}
			for h := range 16 {
				ps = append(ps, bitsParam(fmt.Sprintf("INIT_%X", h),
					r.Const(256, "01")))
			}
			ps = append(ps,
				bitsParam("READ_MODE", rtl.Uint(32, uint64((mode+i)%4))),
				bitsParam("WRITE_MODE", rtl.Uint(32, uint64(mode))))
			add(80, "SB_RAM40_4K"+k, ps...)
		}
	}
	for i := range 40 {
		var ps []rtl.Param
		set := func(name string, w int, v uint64) {
			ps = append(ps, bitsParam(name, rtl.Uint(w, v)))
		}
		one := func(name string, n int) {
			v := uint64(0)
			if r.Bool(n) {
				v = 1
			}
			set(name, 1, v)
		}
		bytes := uint64(r.Intn(4) / 3)
		one("A_REG", 2)
		one("A_SIGNED", 2)
		set("BOTADDSUB_CARRYSELECT", 2, uint64(r.Intn(4)))
		set("BOTADDSUB_LOWERINPUT", 2, uint64(r.Intn(4)))
		one("BOTADDSUB_UPPERINPUT", 2)
		set("BOTOUTPUT_SELECT", 2, uint64((i+r.Intn(2))%4))
		one("BOT_8x8_MULT_REG", 3)
		one("B_REG", 2)
		one("B_SIGNED", 2)
		one("C_REG", 2)
		one("D_REG", 2)
		set("MODE_8x8", 1, bytes)
		one("NEG_TRIGGER", 5)
		if bytes == 0 {
			one("PIPELINE_16x16_MULT_REG1", 3)
			one("PIPELINE_16x16_MULT_REG2", 3)
		}
		set("TOPADDSUB_CARRYSELECT", 2, uint64(r.Intn(4)))
		set("TOPADDSUB_LOWERINPUT", 2, uint64(r.Intn(4)))
		one("TOPADDSUB_UPPERINPUT", 2)
		set("TOPOUTPUT_SELECT", 2, uint64(i%4))
		one("TOP_8x8_MULT_REG", 3)
		add(60, "SB_MAC16", ps...)
	}
	return out
}

func isClock(port string) bool {
	return port == "C" || strings.HasSuffix(port, "CLK") ||
		strings.HasSuffix(port, "CLKN") || strings.HasSuffix(port, "_CLK")
}

// fill makes the steps. Resets are active in the first ones and rare
// later, and addresses stay small, so that reads find what was written.
func (c *Case) fill(steps int) {
	m := ice40.Primitive(c.Of)
	r := rtltest.NewRand(uint64(len(c.Name)) + uint64(steps))
	var now []rtl.Const
	mac := c.Of == "SB_MAC16"
	clock := func(p string) bool {
		if mac {
			return p == "CLK" // C is data
		}
		return isClock(p) && !strings.HasPrefix(c.Of, "SB_IO")
	}
	for _, p := range m.Ports {
		if p.Dir == rtl.In {
			c.In = append(c.In, m.Nets[p.Net].Name)
			now = append(now, rtl.Fill(m.Nets[p.Net].Width, rtl.Zero))
		}
	}
	for s := range steps {
		next := append([]rtl.Const(nil), now...)
		for i, p := range c.In {
			w := len(now[i])
			if clock(p) != (s%2 == 1) {
				continue
			}
			switch {
			case clock(p):
				next[i] = rtl.Uint(1, uint64(s/2%2))
			case strings.Contains(p, "RST"):
				next[i] = rtl.Fill(w, rtl.Zero)
				if s < 6 || r.Bool(12) {
					next[i] = rtl.Fill(w, rtl.One)
				}
			case mac && w == 1:
				if next[i] = "0"; r.Bool(4) != (p == "CE") {
					next[i] = "1"
				}
			case strings.HasSuffix(p, "ADDR"):
				next[i] = r.Const(3, "01") + rtl.Fill(6, rtl.Zero) +
					r.Const(2, "01")
			default:
				next[i] = r.Const(w, "01")
			}
		}
		now = next
		c.Steps = append(c.Steps, now)
	}
}

// Outputs returns the output ports of the cell, and its pad.
func (c *Case) Outputs() (names []string, width int) {
	m := ice40.Primitive(c.Of)
	for _, p := range m.Ports {
		if p.Dir != rtl.In {
			names = append(names, m.Nets[p.Net].Name)
			width += m.Nets[p.Net].Width
		}
	}
	return names, width
}

// Run returns the outputs of the model after every step, one after the
// other in one constant.
func (c *Case) Run() ([]rtl.Const, error) {
	n := &rtl.Instance{Of: c.Of, Params: c.Params}
	outs, _ := c.Outputs()
	for _, p := range c.In {
		n.Conns = append(n.Conns, rtl.Conn{Port: p, Sig: rtl.C("0")})
	}
	for _, p := range outs {
		n.Conns = append(n.Conns, rtl.Conn{Port: p, Dir: rtl.Out,
			Sig: rtl.Sig{{Net: 1, Width: 1}}})
	}
	m, err := ice40.Model(n)
	if err != nil {
		return nil, err
	}
	d := &rtl.Design{Top: m.Name, Modules: []*rtl.Module{m}}
	if err := rtl.Validate(d); err != nil {
		return nil, err
	}
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		return nil, err
	}
	x := p.New()
	var got []rtl.Const
	for _, s := range c.Steps {
		for i, v := range s {
			if !x.Set(p.Net(c.In[i]), v) {
				return nil, fmt.Errorf("cannot set %s", c.In[i])
			}
		}
		if err := x.Settle(); err != nil {
			return nil, err
		}
		all := rtl.Const("")
		for _, o := range outs {
			all += x.Get(p.Net(o))
		}
		got = append(got, all)
	}
	return got, nil
}

// Verilog returns a test bench that prints the name of the case and the
// outputs of every step.
func Verilog(cases []Case) string {
	var b strings.Builder
	b.WriteString("`timescale 1ps/1ps\n")
	for i := range cases {
		c := &cases[i]
		m := ice40.Primitive(c.Of)
		fmt.Fprintf(&b, "module t%d;\n", i)
		var conns, outs []string
		for _, p := range m.Ports {
			n := &m.Nets[p.Net]
			kind := "reg"
			if p.Dir != rtl.In {
				kind, outs = "wire", append(outs, n.Name)
			}
			fmt.Fprintf(&b, "  %s [%d:0] %s;\n", kind, n.Width-1, n.Name)
			conns = append(conns, fmt.Sprintf(".%s(%s)", n.Name, n.Name))
		}
		var ps []string
		for _, p := range c.Params {
			ps = append(ps, fmt.Sprintf(".%s(%d'b%s)", p.Name,
				len(p.Bits), p.Bits))
		}
		fmt.Fprintf(&b, "  %s #(%s) u (%s);\n", c.Of, strings.Join(ps, ","),
			strings.Join(conns, ","))
		// From x to 0 is an edge in Verilog: have it before the test.
		b.WriteString("  initial begin\n")
		for _, p := range c.In {
			fmt.Fprintf(&b, "    %s = 0;\n", p)
		}
		b.WriteString("    #10;\n")
		for _, s := range c.Steps {
			for k, v := range s {
				fmt.Fprintf(&b, "    %s = %d'b%s;\n", c.In[k], len(v), v)
			}
			fmt.Fprintf(&b, "    #10 $display(\"%s %%b\", {%s});\n", c.Name,
				strings.Join(outs, ","))
		}
		b.WriteString("  end\nendmodule\n")
	}
	return b.String()
}

// Pack writes bits as hex digits; one with an unknown bit is x.
func Pack(c rtl.Const) string {
	c = rtl.Fill(-len(c)&3, rtl.Zero) + c
	b := make([]byte, 0, len(c)/4)
	for i := 0; i < len(c); i += 4 {
		v, ok := c[i : i+4].Uint64()
		if !ok {
			b = append(b, 'x')
			continue
		}
		b = append(b, "0123456789abcdef"[v])
	}
	return string(b)
}

// Compare runs all cases and compares them with a recording: a line per
// case with its name and the outputs of every step from Pack. Where the
// recording or the model is x there is nothing to compare; known counts
// the digits where neither is.
func Compare(recording string, cases []Case) (known int, probs []string) {
	rec := map[string][]string{}
	for line := range strings.Lines(recording) {
		if f := strings.Fields(line); len(f) > 0 && f[0] != "#" {
			rec[f[0]] = f[1:]
		}
	}
	for i := range cases {
		c := &cases[i]
		got, err := c.Run()
		if err != nil {
			probs = append(probs, fmt.Sprintf("%s: %v", c.Name, err))
			continue
		}
		want := rec[c.Name]
		if len(want) != len(got) {
			probs = append(probs, c.Name+": not recorded")
			continue
		}
		for s := range got {
			a, b := Pack(got[s]), want[s]
			if len(a) != len(b) {
				probs = append(probs, c.Name+": another width")
				break
			}
			for k := range a {
				if a[k] == 'x' || b[k] == 'x' {
					continue
				}
				if known++; a[k] != b[k] {
					probs = append(probs, fmt.Sprintf(
						"%s: step %d is %s, recorded %s", c.Name, s, a, b))
					break
				}
			}
		}
	}
	return known, probs
}

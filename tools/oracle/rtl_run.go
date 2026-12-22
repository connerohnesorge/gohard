package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

func recordRTL(_ *ctx, tl *toolset, t target) ([]goldenFile, error) {
	yosys, err := tl.get("yosys")
	if err != nil {
		return nil, err
	}
	iverilog, err := tl.get("iverilog")
	if err != nil {
		return nil, err
	}
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return nil, err
	}
	keep := false
	defer func() {
		if !keep {
			w.close()
		}
	}()
	cases := rtlCases(t.Ref.Name)
	files := make([]*rtlFiles, len(cases))
	var script strings.Builder
	put := func(name string, b []byte) {
		err = errors.Join(err, os.WriteFile(filepath.Join(w.dir, name), b,
			0o644))
	}
	read := []string{"read_rtlil", "read_json", "read_blif -wideports"}
	for i, c := range cases {
		f, ferr := rtlExport(c)
		if ferr != nil {
			return nil, fmt.Errorf("%s: %w", c.name, ferr)
		}
		files[i] = f
		put(fmt.Sprintf("%d.yw", i), rtlWitness(f.run))
		for k, text := range f.text {
			if text == nil {
				continue
			}
			name := fmt.Sprintf("%d.%s", i, rtlRoutes[k])
			put(name, text)
			top := export.TopID(c.d)
			if k == 3 {
				// A memory cell of another name, or Yosys writes it as
				// behavioural code.
				fmt.Fprintf(&script, "read_rtlil %s\n"+
					"chtype -set mem_oracle t:$mem_v2\n"+
					"write_verilog -noexpr -norename -noattr %d.v\n"+
					"design -reset\n", name, i)
				continue
			}
			// sim cannot do $macc_v2 (Yosys 0.72 fails) nor memories with
			// clocked read ports nor tribufs, so Yosys's own passes
			// rewrite those. Two write ports on one word make it loop
			// for ever: memory_map turns such memories into registers.
			writes := ""
			if manyWrites(c.d) && c.noBLIF == "" {
				writes = "memory_map\n"
			}
			check := "check -assert\n"
			if c.undriven {
				check = ""
			}
			fmt.Fprintf(&script, "%s %s\nhierarchy -check -top %s\n"+
				check+"maccmap -unmap\nmemory_nordff\n"+writes+"tribuf -formal\n"+
				"sim -r %d.yw -vcd %s.vcd %s\ndesign -reset\n", read[k],
				name, top, i, name, top)
		}
	}
	put("run.ys", []byte(script.String()))
	if err != nil {
		return nil, err
	}
	out, code, err := yosys.run(w.dir, "-q", "-s", "run.ys")
	if err != nil {
		return nil, err
	}
	if code != 0 {
		keep = true
		return nil, fmt.Errorf("%s: yosys: exit %d\n%s", w.dir, code,
			tail(out))
	}
	lib, err := simlib(yosys)
	if err != nil {
		return nil, err
	}
	put("simlib.v", lib)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s, iverilog %s\n", yosys.version,
		iverilog.version)
	fmt.Fprintf(&b, "# case, sha256, then bits/unknown for %s\n",
		strings.Join(rtlRoutes, ", "))
	lines := make([]string, len(cases))
	errs := make([]error, len(cases))
	var wg sync.WaitGroup
	sem := make(chan bool, 3)
	for i := range cases {
		wg.Go(func() {
			sem <- true
			lines[i], errs[i] = rtlResult(w.dir, i, cases[i], files[i],
				iverilog)
			<-sem
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		keep = true
		return nil, fmt.Errorf("%s: %w", w.dir, err)
	}
	for _, l := range lines {
		b.WriteString(l)
	}
	return []goldenFile{{Name: t.Files[0], Data: b.Bytes()}}, nil
}

// manyWrites reports a memory with several write ports.
func manyWrites(d *rtl.Design) bool {
	for _, m := range d.Modules {
		for i := range m.Cells {
			if x := m.Cells[i].Mem; x != nil && len(x.Writes) > 1 {
				return true
			}
		}
	}
	return false
}

func tail(s string) string {
	l := strings.Split(strings.TrimSpace(s), "\n")
	return strings.Join(l[max(0, len(l)-20):], "\n")
}

// simlib returns Yosys's models of its cells.
func simlib(yosys *tool) ([]byte, error) {
	bin, err := filepath.EvalSymlinks(yosys.path)
	if err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(bin)),
		"share", "yosys", "simlib.v"))
	return bytes.Replace(b, []byte("module \\$mem_v2 "),
		[]byte("module mem_oracle "), 1), err
}

func rtlResult(dir string, i int, c rtlCase, f *rtlFiles, iverilog *tool) (
	string, error,
) {
	line := []string{c.name, f.hash()}
	var errs []error
	for k, r := range rtlRoutes {
		if f.text[k] == nil {
			line = append(line, "-")
			continue
		}
		run := f.run
		var got [][]rtl.Const
		var err error
		if k == 3 {
			run = f.flatRun
			got, err = runVerilog(dir, i, f, iverilog)
		} else {
			var b []byte
			b, err = os.ReadFile(filepath.Join(dir,
				fmt.Sprintf("%d.%s.vcd", i, r)))
			if err == nil {
				got, err = readSimVCD(run, b)
			}
		}
		var n rtlCount
		if err == nil {
			n, err = compareRTL(run, got, k == 3)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("%d %s: %s: %w", i, c.name, r,
				err))
		}
		line = append(line, n.String())
	}
	return strings.Join(line, " ") + "\n", errors.Join(errs...)
}

// rtlWitness writes the inputs as a Yosys witness file, in which clocks
// are inputs like any other. Every step is there twice: Yosys 0.72's
// sim gives a register with an asynchronous load the value that Load had
// one step ago, so it needs a second one to come to rest.
func rtlWitness(r *rtlRun) []byte {
	type signal struct {
		Path     []string `json:"path"`
		Offset   int      `json:"offset"`
		Width    int      `json:"width"`
		InitOnly bool     `json:"init_only"`
	}
	type step struct {
		Bits string `json:"bits"`
	}
	w := struct {
		Format    string   `json:"format"`
		Generator string   `json:"generator"`
		Clocks    []string `json:"clocks"`
		Signals   []signal `json:"signals"`
		Steps     []step   `json:"steps"`
	}{Format: "Yosys Witness Trace", Generator: "gohard",
		Clocks: []string{}, Signals: []signal{}}
	for _, n := range r.in {
		w.Signals = append(w.Signals, signal{
			Path: []string{export.ID(n.Name)}, Width: n.Width,
		})
	}
	for _, in := range r.ins {
		s := ""
		for _, c := range in {
			s = string(c) + s
		}
		w.Steps = append(w.Steps, step{s}, step{s})
	}
	b, _ := json.Marshal(w)
	return b
}

// readSimVCD reads the outputs of r from a VCD file of Yosys's sim,
// which has 10 time units for each half of a step (rtlWitness).
func readSimVCD(r *rtlRun, data []byte) ([][]rtl.Const, error) {
	at := map[string]int{} // by VCD identifier
	now := make([]rtl.Const, len(r.out))
	names := map[string]int{}
	for i, n := range r.out {
		names[strings.TrimPrefix(export.ID(n.Name), `\`)] = i
		now[i] = rtl.Fill(n.Width, rtl.X)
	}
	var out [][]rtl.Const
	depth, time := 0, 0
	flush := func(until int) {
		for len(out) < min(until, len(r.res)) {
			out = append(out, slices.Clone(now))
		}
	}
	for l := range strings.SplitSeq(string(data), "\n") {
		f := strings.Fields(l)
		switch {
		case len(f) == 0:
		case f[0] == "$scope":
			depth++
		case f[0] == "$upscope":
			depth--
		case f[0] == "$var" && depth == 1 && len(f) > 4:
			if i, ok := names[strings.TrimPrefix(f[4], `\`)]; ok {
				at[f[3]] = i
			}
		case f[0][0] == '#':
			if _, err := fmt.Sscanf(f[0], "#%d", &time); err != nil {
				return nil, err
			}
			flush(time / 20)
		case f[0][0] == 'b' && len(f) == 2:
			if i, ok := at[f[1]]; ok {
				v := rtl.Const(f[0][1:])
				if n := r.out[i].Width - len(v); n > 0 {
					v = rtl.Fill(n, rtl.Zero) + v
				}
				now[i] = v
			}
		}
	}
	flush(len(r.res))
	if len(at) != len(r.out) {
		return nil, fmt.Errorf("%d of %d outputs in the VCD", len(at),
			len(r.out))
	}
	return out, nil
}

func verilogName(
	id string,
) string {
	return `\` + strings.TrimPrefix(id, `\`) + " "
}

// testbench drives the Verilog of case i. Clocks change one time unit
// before the other inputs. After the first settling the state is set to
// the reference's: a Verilog register takes the change of its clock
// from x to 1 for an edge, and write_verilog -noexpr loses power-up
// values.
func testbench(f *rtlFiles) []byte {
	var b bytes.Buffer
	p := func(format string, a ...any) { fmt.Fprintf(&b, format+"\n", a...) }
	r := f.flatRun
	p("module tb;")
	var outs, conns []string
	for i, n := range r.in {
		p("reg [%d:0] i%d;", n.Width-1, i)
		conns = append(conns, fmt.Sprintf(".%s(i%d)",
			verilogName(export.ID(n.Name)), i))
	}
	for i, n := range r.out {
		p("wire [%d:0] o%d;", n.Width-1, i)
		outs = append(outs, fmt.Sprintf("o%d", i))
		conns = append(conns, fmt.Sprintf(".%s(o%d)",
			verilogName(export.ID(n.Name)), i))
	}
	p("%s dut(%s);", verilogName(export.TopID(f.flat)),
		strings.Join(conns, ", "))
	p("initial begin")
	show := `$display("%b` + strings.Repeat(" %b", max(0, len(outs)-1)) +
		`", ` + strings.Join(outs, ", ") + ");"
	for i, in := range r.ins {
		for _, clock := range []bool{true, false} {
			for k, n := range r.in {
				if (n.Name == "clk" || n.Name == "clk2") == clock &&
					(i == 0 || r.ins[i-1][k] != in[k]) {
					p("i%d = %d'b%s;", k, n.Width, in[k])
				}
			}
			p("#1;")
		}
		if i == 0 {
			p("%s", restore(f))
		}
		p("#8;")
		p("%s", show)
	}
	p("end")
	p("endmodule")
	return b.Bytes()
}

// restore sets every register and memory to its state after step 0.
func restore(f *rtlFiles) string {
	var b strings.Builder
	m, p := f.flatRun.start, f.flatRun.start.Program()
	flat, pm := f.flat.Module(f.flat.Top), p.Module()
	get := func(net rtl.NetID) rtl.Const {
		return m.Get(p.Net(flat.Net(net).Name))
	}
	set := func(cell, what string, v rtl.Const) {
		fmt.Fprintf(&b, "dut.%s.%s = %d'b%s;\n",
			verilogName(export.ID(cell)), what, len(v), v)
	}
	for i := range flat.Cells {
		c := &flat.Cells[i]
		if c.Reg != nil {
			set(c.Name, "Q", get(c.Y))
		}
		if c.Mem == nil {
			continue
		}
		data := rtl.Const("")
		for _, r := range c.Mem.Reads {
			data = get(r.Data) + data
		}
		if data != "" {
			set(c.Name, "RD_DATA", data)
		}
		for k := range pm.Cells {
			if pm.Cells[k].Name != c.Name {
				continue
			}
			for a := range c.Mem.Depth {
				set(c.Name, fmt.Sprintf("memory[%d]", a),
					m.Word(rtl.CellID(k), a))
			}
		}
	}
	return b.String()
}

func runVerilog(dir string, i int, f *rtlFiles, iverilog *tool) (
	[][]rtl.Const, error,
) {
	tb := fmt.Sprintf("%d.tb.v", i)
	if err := os.WriteFile(filepath.Join(dir, tb), testbench(f),
		0o644); err != nil {
		return nil, err
	}
	vvp := fmt.Sprintf("%d.vvp", i)
	out, code, err := iverilog.run(dir, "-g2012",
		// Without it a clocked read port may see the new word: the block
		// wakes itself before it has noted the clock.
		"-DSIMLIB_MEMDELAY=0", "-DSIMLIB_NOCHECKS", "-s", "tb", "-o", vvp, tb,
		fmt.Sprintf("%d.v", i), "simlib.v")
	if err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("iverilog: %s", tail(out))
	}
	sim := *iverilog
	sim.path = filepath.Join(filepath.Dir(iverilog.path), "vvp")
	if out, code, err = sim.run(dir, "-n", vvp); err != nil {
		return nil, err
	}
	if code != 0 {
		return nil, fmt.Errorf("vvp: %s", tail(out))
	}
	var got [][]rtl.Const
	for l := range strings.Lines(out) {
		var step []rtl.Const
		for _, s := range strings.Fields(l) {
			step = append(step, rtl.Const(s))
		}
		if len(step) != len(f.flatRun.out) {
			return nil, fmt.Errorf("vvp: unexpected %q", l)
		}
		got = append(got, step)
	}
	return got, nil
}

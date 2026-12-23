package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v3/internal/span"
	"github.com/connerohnesorge/gohard/v3/internal/techmap"
)

// The techmap target of the rtl section (#99) takes small designs from
// GoHard's own iCE40 netlist to a bitstream, with nothing of Yosys on
// the way, and records synth_ice40's result for the same RTLIL beside
// it. SymbiYosys proves with Yosys's cells_sim.v that the netlist
// refines the design, and must refute the netlist with one table of a
// LUT inverted.

type techmapDesign struct {
	dir, name string
	device    techmap.Device
	// prove is false if the state space is too big for the solver. Then
	// only the tests of the mapper compare netlist and design.
	prove bool
}

const techmapExamples = "internal/techmap/testdata"

var techmapDesigns = []techmapDesign{
	{rtlExamples, "counter", techmap.HX1K, true},
	{rtlExamples, "fsm", techmap.HX1K, true},
	{rtlExamples, "ram", techmap.HX1K, true},
	{techmapExamples, "blinky_fsm", techmap.HX1K, true},
	{techmapExamples, "blinky_fsm", techmap.UP5K, true},
	{techmapExamples, "adder", techmap.HX1K, true},
	{techmapExamples, "bram", techmap.HX1K, false},
	{techmapExamples, "mac", techmap.UP5K, false},
	{techmapExamples, "lane", techmap.HX8K, false},
}

// techmapRun is one mapped design; every file is a function of the
// repository.
type techmapRun struct {
	d                   *rtl.Design
	rep                 *techmap.Report
	il, json, bad       []byte
	sby, refuted, yosys []byte
}

func techmapFiles(x *ctx, t techmapDesign) (*techmapRun, error) {
	b, err := readRepo(x.root, path.Join(t.dir, t.name+".rtl"))
	if err != nil {
		return nil, err
	}
	src, err := readRepo(x.root, path.Join(t.dir, t.name+".vhd"))
	if err != nil {
		return nil, err
	}
	r := &techmapRun{}
	if r.d, err = rtl.Decode(b); err != nil {
		return nil, err
	}
	text := span.NewIndex(src)
	texts := func(span.FileID) *span.Index { return text }
	if r.il, err = export.RTLIL(r.d,
		export.Options{Texts: texts}); err != nil {
		return nil, err
	}
	var out *rtl.Design
	out, r.rep, err = techmap.Map(r.d, techmap.Options{
		Device: t.device, DSP: t.device == techmap.UP5K,
	})
	if err != nil {
		return nil, err
	}
	o := export.Options{Mapped: true, Texts: texts}
	if r.json, err = export.JSON(out, o); err != nil {
		return nil, err
	}
	if t.prove {
		breakLUT(out)
		if r.bad, err = export.JSON(out, o); err != nil {
			return nil, err
		}
		if r.sby, err = techmapProof(r.d, "good.json"); err != nil {
			return nil, err
		}
		if r.refuted, err = techmapProof(r.d, "bad.json"); err != nil {
			return nil, err
		}
	}
	dsp, dev := "", "hx"
	if t.device == techmap.UP5K {
		dsp, dev = " -dsp", "u"
	}
	r.yosys = []byte("read_rtlil gohard.il; synth_ice40 -device " + dev +
		dsp + " -top " + export.TopID(r.d) + " -json yosys.json")
	return r, nil
}

// breakLUT inverts the table of the first LUT.
func breakLUT(d *rtl.Design) {
	for _, c := range d.Module(d.Top).Cells {
		if c.Inst == nil || c.Inst.Of != "SB_LUT4" {
			continue
		}
		b := []byte(c.Inst.Params[0].Bits)
		for i := range b {
			b[i] ^= 1
		}
		c.Inst.Params[0].Bits = rtl.Const(b)
		return
	}
}

func techmapProof(d *rtl.Design, gate string) ([]byte, error) {
	return export.SBY(d, export.Equiv{
		Gold: export.EquivSide{Read: []string{"read_rtlil gohard.il"}},
		Gate: export.EquivSide{Read: []string{
			// The models replace the empty modules of the netlist.
			"read_json " + gate, "delete =A:blackbox",
			"read_verilog -defer " +
				"-D NO_ICE40_DEFAULT_ASSIGNMENTS +/ice40/cells_sim.v",
		}},
		Files: []string{"gohard.il", gate},
	})
}

func (r *techmapRun) line(t techmapDesign) string {
	h := sha256.New()
	for _, b := range [][]byte{
		r.il, r.json, r.bad, r.sby, r.refuted, r.yosys,
	} {
		fmt.Fprintf(h, "%d\n", len(b))
		h.Write(b)
	}
	c := r.rep
	return fmt.Sprintf("%s %s %x %d/%d/%d/%d/%d", t.name, t.device,
		h.Sum(nil), c.LUTs, c.FFs, c.Carries, c.BRAMs, c.DSPs)
}

func recordTechmap(x *ctx, tl *toolset) ([]byte, error) {
	tools := map[string]*tool{}
	for _, n := range []string{"yosys", "nextpnr-ice40", "sby"} {
		t, err := tl.get(n)
		if err != nil {
			return nil, err
		}
		tools[n] = t
	}
	icepack := *tools["yosys"]
	icepack.name = "icepack"
	icepack.path = filepath.Join(filepath.Dir(icepack.path), "icepack")
	tools["icepack"] = &icepack
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s, nextpnr-ice40 %s, seed 1\n",
		tools["yosys"].version, tools["nextpnr-ice40"].version)
	b.WriteString("# design, device, sha256, " +
		"LUTs/registers/carries/RAMs/DSPs,\n" +
		"# the same of synth_ice40, MHz after routing of both,\n" +
		"# critical-path nets with src, three equal bitstreams,\n" +
		"# proof of the netlist, proof of a wrong one\n")
	for _, t := range techmapDesigns {
		r, err := techmapFiles(x, t)
		if err == nil {
			var rest string
			rest, err = recordTechmapDesign(t, r, tools)
			fmt.Fprintln(&b, r.line(t), rest)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", t.name, err)
		}
	}
	return b.Bytes(), nil
}

func recordTechmapDesign(t techmapDesign, r *techmapRun,
	tools map[string]*tool,
) (string, error) {
	w, err := newWorkDir(map[string][]byte{
		"gohard.il": r.il, "good.json": r.json, "bad.json": r.bad,
		"good.sby": r.sby, "bad.sby": r.refuted,
	}, []string{
		"gohard.il", "good.json", "bad.json", "good.sby", "bad.sby",
	})
	if err != nil {
		return "", err
	}
	defer w.close()
	run := func(name string, args ...string) (string, error) {
		out, code, err := tools[name].run(w.dir, args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("%s: %s", name, tail(out))
		}
		return out, err
	}
	if _, err := run("yosys", "-q", "-p", string(r.yosys)); err != nil {
		return "", err
	}
	part := []string{"--hx1k", "--package", "tq144"}
	if t.device == techmap.UP5K {
		part = []string{"--up5k", "--package", "sg48"}
	}
	// place returns the bitstream and the report.
	place := func(in string) (bin, rep []byte, err error) {
		if _, err := run("nextpnr-ice40", append(slices.Clone(part), "-q",
			"--seed", "1", "--threads", "1", "--pcf-allow-unconstrained",
			"--json", in, "--asc", "out.asc",
			"--report", "out.rep")...); err != nil {
			return nil, nil, err
		}
		if _, err := run("icepack", "out.asc", "out.bin"); err != nil {
			return nil, nil, err
		}
		bin, err1 := os.ReadFile(filepath.Join(w.dir, "out.bin"))
		rep, err2 := os.ReadFile(filepath.Join(w.dir, "out.rep"))
		return bin, rep, errors.Join(err1, err2)
	}
	var first, rep []byte
	for i := range 3 {
		var bin []byte
		if bin, rep, err = place("good.json"); err != nil {
			return "", err
		}
		if i == 0 {
			first = bin
		} else if !bytes.Equal(bin, first) {
			return "", fmt.Errorf("run %d gives another bitstream", i+1)
		}
	}
	nets, traced, err := pathSources(rep)
	if err != nil {
		return "", err
	}
	_, base, err := place("yosys.json")
	if err != nil {
		return "", err
	}
	counts, err := mappedCounts(filepath.Join(w.dir, "yosys.json"),
		export.TopID(r.d))
	if err != nil {
		return "", err
	}
	proofs := [2]string{"-", "-"}
	if t.prove {
		for i, f := range []string{"good.sby", "bad.sby"} {
			out, _, err := tools["sby"].run(w.dir, "-f", f)
			if err != nil {
				return "", err
			}
			want := []string{"PASS", "FAIL"}[i]
			if !strings.Contains(out, "DONE ("+want) {
				return "", fmt.Errorf("%s, want %s: %s", f, want,
					tail(out))
			}
			proofs[i] = want
		}
	}
	return fmt.Sprintf("%s %s/%s %d/%d same %s %s", counts, fmaxOf(rep),
		fmaxOf(base), traced, nets, proofs[0], proofs[1]), nil
}

// mappedCounts counts the cells of a netlist of synth_ice40.
func mappedCounts(file, top string) (string, error) {
	b, err := os.ReadFile(file)
	if err != nil {
		return "", err
	}
	n, err := export.ReadJSON(b)
	if err != nil {
		return "", err
	}
	m := n.Module(`\` + top)
	if m == nil {
		return "", errors.New("no top module in the JSON")
	}
	var c [5]int
	for i := range m.Cells {
		k := strings.TrimPrefix(m.Cells[i].Type, `\`)
		for j, p := range []string{
			"SB_LUT4", "SB_DFF", "SB_CARRY", "SB_RAM40_4K", "SB_MAC16",
		} {
			if strings.HasPrefix(k, p) {
				c[j]++
			}
		}
	}
	return fmt.Sprintf("%d/%d/%d/%d/%d", c[0], c[1], c[2], c[3], c[4]), nil
}

// fmaxOf returns the clock rate of a nextpnr report, "-" without one.
func fmaxOf(report []byte) string {
	var r struct {
		Fmax map[string]struct{ Achieved float64 }
	}
	if json.Unmarshal(report, &r) != nil || len(r.Fmax) != 1 {
		return "-"
	}
	clock := slices.Sorted(maps.Keys(r.Fmax))[0]
	return fmt.Sprintf("%.1f", r.Fmax[clock].Achieved)
}

func checkTechmap(x *ctx, data []byte) []string {
	lines := recordedLines(data)
	var probs []string
	for i, t := range techmapDesigns {
		r, err := techmapFiles(x, t)
		if err != nil {
			probs = append(probs, t.name+": "+err.Error())
			continue
		}
		if i >= len(lines) || !strings.HasPrefix(lines[i],
			r.line(t)+" ") {
			probs = append(probs, t.name+": the netlist changed: "+rerun+
				" rtl")
		}
	}
	return probs
}

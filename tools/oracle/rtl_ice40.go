package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// The ice40 target of the rtl section takes the example designs from
// GoHard's RTLIL alone to a bitstream: check -assert, synth_ice40,
// nextpnr-ice40 with a fixed seed and one thread, icepack. It records
// that three runs give the same bytes, and which part of the mapped
// cells and of the nets on critical paths still says where in the VHDL
// it comes from. Yosys's memory passes drop that, so ram has none though
// its $mem_v2 has a src. Then the mapped netlist goes through GoHard's JSON
// reader and writer; nextpnr must place that too, and SymbiYosys must
// prove that it refines the RTLIL it was made of.

// ice40Mapped is the netlist that GoHard writes again.
const ice40Mapped = "mapped.json"

func ice40Export(x *ctx, name string) (*rtl.Design, []byte, []byte,
	error) {
	d, src, err := readExample(x, name)
	if err != nil {
		return nil, nil, nil, err
	}
	text := span.NewIndex(src)
	il, err := export.RTLIL(d, export.Options{
		Texts: func(span.FileID) *span.Index { return text },
		Root:  "tb.dut",
	})
	if err != nil {
		return nil, nil, nil, err
	}
	sby, err := export.SBY(d, export.Equiv{
		Gold: export.EquivSide{Read: []string{"read_rtlil gohard.il"}},
		Gate: export.EquivSide{Read: []string{
			// The models replace the empty modules of the netlist.
			"read_json " + ice40Mapped, "delete =A:blackbox",
			"read_verilog -defer " +
				"-D NO_ICE40_DEFAULT_ASSIGNMENTS +/ice40/cells_sim.v",
		}},
		Files: []string{"gohard.il", ice40Mapped},
	})
	return d, il, sby, err
}

func ice40Hash(il, sby []byte) string {
	return equivRun{files: []namedFile{
		{"gohard.il", il}, {"run.sby", sby},
	}}.hash()
}

func recordICE40(x *ctx, tl *toolset) ([]byte, error) {
	tools := map[string]*tool{}
	for _, n := range []string{"yosys", "nextpnr-ice40", "sby"} {
		t, err := tl.get(n)
		if err != nil {
			return nil, err
		}
		tools[n] = t
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s, nextpnr-ice40 %s, seed 1, hx1k-tq144\n",
		tools["yosys"].version, tools["nextpnr-ice40"].version)
	b.WriteString("# design, sha256, cells with src, critical-path nets " +
		"with src,\n# three equal runs, netlist written again\n")
	for _, e := range equivDesigns {
		line, err := recordICE40Design(x, e.name, tools)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.name, err)
		}
		fmt.Fprintln(&b, e.name, line)
	}
	return b.Bytes(), nil
}

func recordICE40Design(x *ctx, name string, tools map[string]*tool) (
	string, error,
) {
	d, il, sby, err := ice40Export(x, name)
	if err != nil {
		return "", err
	}
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return "", err
	}
	defer w.close()
	file := func(n string) string { return filepath.Join(w.dir, n) }
	if err := errors.Join(
		os.WriteFile(file("gohard.il"), il, 0o644),
		os.WriteFile(file("run.sby"), sby, 0o644),
	); err != nil {
		return "", err
	}
	run := func(t *tool, args ...string) error {
		out, code, err := t.run(w.dir, args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("%s: %s", t.name, tail(out))
		}
		return err
	}
	icepack := *tools["yosys"]
	icepack.name = "icepack"
	icepack.path = filepath.Join(filepath.Dir(icepack.path), "icepack")
	place := func(in, out string) error {
		return errors.Join(run(tools["nextpnr-ice40"], "-q", "--hx1k",
			"--package", "tq144", "--seed", "1", "--threads", "1",
			"--json", in, "--asc", out+".asc", "--report", out+".rep"),
			run(&icepack, out+".asc", out+".bin"))
	}
	var first [3][]byte
	for i := range 3 {
		if err := errors.Join(run(tools["yosys"], "-q", "-p",
			"read_rtlil gohard.il; check -assert; synth_ice40 -top "+
				export.TopID(d)+" -json out.json"),
			place("out.json", "out")); err != nil {
			return "", err
		}
		for k, f := range []string{"out.json", "out.asc", "out.bin"} {
			got, err := os.ReadFile(file(f))
			if err != nil {
				return "", err
			}
			if i == 0 {
				first[k] = got
			} else if !bytes.Equal(first[k], got) {
				return "", fmt.Errorf("run %d gives another %s", i+1, f)
			}
		}
	}
	net, err := export.ReadJSON(first[0])
	if err != nil {
		return "", err
	}
	cells, sourced := 0, 0
	top := net.Module(`\` + export.TopID(d))
	if top == nil {
		return "", errors.New("no top module in the JSON")
	}
	for i := range top.Cells {
		if cells++; fromVHDL(srcAttr(top.Cells[i].Attrs)) {
			sourced++
		}
	}
	rep, err := os.ReadFile(file("out.rep"))
	if err != nil {
		return "", err
	}
	nets, traced, err := pathSources(rep)
	if err != nil {
		return "", err
	}
	mapped, err := net.Design(export.TopID(d), export.ReadOptions{
		Files: d.Files,
	})
	if err != nil {
		return "", err
	}
	again, err := export.JSON(mapped, export.Options{Mapped: true})
	if err != nil {
		return "", err
	}
	if probs := export.CheckJSON(again); len(probs) > 0 {
		return "", errors.New(strings.Join(probs, "\n"))
	}
	if err := os.WriteFile(file(ice40Mapped), again, 0o644); err != nil {
		return "", err
	}
	if err := place(ice40Mapped, "again"); err != nil {
		return "", err
	}
	out, _, err := tools["sby"].run(w.dir, "-f", "run.sby")
	if err != nil {
		return "", err
	}
	if !strings.Contains(out, "DONE (PASS") {
		return "", fmt.Errorf("sby: %s", tail(out))
	}
	return fmt.Sprintf("%s %d/%d %d/%d same placed,PASS",
		ice40Hash(il, sby), sourced, cells, traced, nets), nil
}

func srcAttr(ps []export.Prop) string {
	for _, p := range ps {
		if p.ID == `\src` {
			return p.Value.Text
		}
	}
	return ""
}

func fromVHDL(src string) bool { return strings.Contains(src, ".vhd:") }

// pathSources counts the nets on the critical paths of a nextpnr report
// and those with a VHDL source.
func pathSources(report []byte) (nets, traced int, err error) {
	var r struct {
		Paths []struct {
			Path []struct {
				Net     string   `json:"net"`
				Sources []string `json:"sources"`
			} `json:"path"`
		} `json:"critical_paths"`
	}
	if err := json.Unmarshal(report, &r); err != nil {
		return 0, 0, err
	}
	for _, p := range r.Paths {
		for _, s := range p.Path {
			if s.Net == "" {
				continue
			}
			if nets++; fromVHDL(strings.Join(s.Sources, "|")) {
				traced++
			}
		}
	}
	return nets, traced, nil
}

func checkICE40(x *ctx, data []byte) []string {
	lines := recordedLines(data)
	var probs []string
	traced := 0
	for i, e := range equivDesigns {
		_, il, sby, err := ice40Export(x, e.name)
		if err != nil {
			return []string{err.Error()}
		}
		if i >= len(lines) || !strings.HasPrefix(lines[i],
			e.name+" "+ice40Hash(il, sby)+" ") {
			probs = append(probs, e.name+": the RTLIL changed: "+rerun+
				" rtl")
			continue
		}
		f := strings.Fields(lines[i])
		got, all, ok := strings.Cut(f[2], "/")
		n, err1 := strconv.Atoi(got)
		m, err2 := strconv.Atoi(all)
		if !ok || err1 != nil || err2 != nil || n > m {
			probs = append(probs, e.name+": bad count "+f[2])
		}
		traced += n
	}
	if traced == 0 && len(probs) == 0 {
		probs = append(probs, "no mapped cell has a source")
	}
	return probs
}

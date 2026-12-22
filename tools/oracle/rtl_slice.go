package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
)

// The slice target of the rtl section proves for the designs of #107
// what icesim samples: with SymbiYosys, that GoHard's IR refines the
// netlist GHDL makes of the same VHDL, and that the mapped netlist
// refines the IR. Each proof has one of a design with a fault, which
// must fail. The IR comes from `gohard synth`.

// sliceProofs are the designs of testdata/fpga that SymbiYosys can do.
// Those of macc, with its multiplier, did not end in 8 and 15 minutes;
// rtl_unbounded.go has them and the system.
var sliceProofs = []struct {
	name   string
	device techmap.Device
	fault  func(m *rtl.Module)
	mapped bool
}{
	{"blinky_fsm", techmap.UP5K, func(m *rtl.Module) {
		onCell(m, rtl.Add, func(c *rtl.Cell) { c.B = rtl.C("0010") })
	}, true},
	{"bram", techmap.UP5K, func(m *rtl.Module) {
		onCell(m, rtl.Mem, func(c *rtl.Cell) {
			x := *c.Mem
			x.Reads = slices.Clone(x.Reads)
			x.Reads[0].Collide = []rtl.Collision{rtl.ReadNew}
			c.Mem = &x
		})
	}, false}, // the netlist is in rtl_unbounded.go
	{"carry", techmap.UP5K, func(m *rtl.Module) {
		onCell(m, rtl.Sub, func(c *rtl.Cell) { c.Kind = rtl.Add })
	}, true},
}

func sliceRuns(x *ctx) ([]equivRun, error) {
	var out []equivRun
	for _, p := range sliceProofs {
		rs, err := sliceRunsOf(x, p.name, p.device, p.fault, p.mapped)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.name, err)
		}
		out = append(out, rs...)
	}
	return out, nil
}

func sliceRunsOf(x *ctx, name string, dev techmap.Device,
	fault func(m *rtl.Module), mapped bool,
) ([]equivRun, error) {
	src, err := readRepo(x.root, path.Join("testdata/fpga", name,
		name+".vhd"))
	if err != nil {
		return nil, err
	}
	e := simenv.New(simenv.Options{Dir: "/w", Files: map[string][]byte{
		"/w/gohard.yaml": nil, "/w/" + name + ".vhd": src}}).Env()
	var text, errs bytes.Buffer
	e.Transport.Stdin = simenv.NewScript(nil)
	e.Transport.Stdout, e.Transport.Stderr = &text, &errs
	if code := cli.Run(context.Background(), e, []string{"synth",
		"--format", "ir"}); code != 0 {
		return nil, fmt.Errorf("gohard synth: %s", tail(errs.String()))
	}
	d, err := rtl.Decode(text.Bytes())
	if err != nil {
		return nil, err
	}
	good, err := export.RTLIL(d, export.Options{})
	if err != nil {
		return nil, err
	}
	bad, err := rtl.Decode(text.Bytes())
	if err != nil {
		return nil, err
	}
	fault(bad.Module(bad.Top))
	wrong, err := export.RTLIL(bad, export.Options{})
	if err != nil {
		return nil, err
	}
	if bytes.Equal(good, wrong) {
		return nil, errors.New("the fault changes nothing")
	}
	// SymbiYosys would leave out a port of one side, and fit another
	// width or direction, without a word.
	check := samePorts(d)
	sby, err := export.SBY(d, export.Equiv{
		Gold: export.EquivSide{Read: append([]string{
			"read_rtlil ghdl.il"}, check...)},
		Gate: export.EquivSide{Read: append([]string{
			"read_rtlil gohard.il"}, check...)},
		Files: []string{"ghdl.il", "gohard.il"},
	})
	if err != nil {
		return nil, err
	}
	run := func(what, want string, files ...namedFile) equivRun {
		return equivRun{name: name + " " + what, want: want,
			files: append([]namedFile{{name + ".vhd", src}}, files...)}
	}
	out := []equivRun{
		run("ghdl>gohard", "PASS", namedFile{"gohard.il", good},
			namedFile{"run.sby", sby}),
		run("ghdl>fault", "FAIL", namedFile{"gohard.il", wrong},
			namedFile{"run.sby", sby}),
	}
	if !mapped {
		return out, nil
	}
	index := span.NewIndex(src)
	o := export.Options{Mapped: true,
		Texts: func(span.FileID) *span.Index { return index }}
	net, _, err := techmap.Map(d, techmap.Options{Device: dev,
		DSP: dev == techmap.UP5K})
	if err != nil {
		return nil, err
	}
	netlist, err := export.JSON(net, o)
	if err != nil {
		return nil, err
	}
	breakLUT(net)
	broken, err := export.JSON(net, o)
	if err != nil {
		return nil, err
	}
	if sby, err = techmapProof(d, "good.json"); err != nil {
		return nil, err
	}
	return append(out,
		run("gohard>netlist", "PASS", namedFile{"gohard.il", good},
			namedFile{"good.json", netlist}, namedFile{"run.sby", sby}),
		run("gohard>fault", "FAIL", namedFile{"gohard.il", good},
			namedFile{"good.json", broken}, namedFile{"run.sby", sby}),
	), nil
}

// samePorts are commands that stop unless the top module has the ports of
// d and no other.
func samePorts(d *rtl.Design) []string {
	m := d.Module(d.Top)
	var ports []proofPort
	for _, p := range m.Ports {
		n := m.Net(p.Net)
		ports = append(ports, proofPort{n.Name, n.Width,
			p.Dir == rtl.Out})
	}
	top := strings.TrimPrefix(export.TopID(d), `\`)
	out := []string{"hierarchy -top " + top, "cd " + top}
	out = append(out, strings.Split(strings.TrimSpace(
		onlyPorts(ports)), "\n")...)
	return append(out, "cd ..")
}

func recordSliceProofs(x *ctx, tl *toolset) ([]byte, error) {
	runs, err := sliceRuns(x)
	if err != nil {
		return nil, err
	}
	return recordProofs(runs, tl, true)
}

func checkSliceProofs(x *ctx, data []byte) []string {
	runs, err := sliceRuns(x)
	if err != nil {
		return []string{err.Error()}
	}
	return checkProofs(runs, data)
}

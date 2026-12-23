package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/techmap/ice40"
)

// The unbounded target of the rtl section has the proofs of the designs
// of #107 for which SymbiYosys finds no end (see sliceProofs): macc,
// the netlist of bram, and the system. They are for any number of
// clock cycles, and each has one of a design with a fault, which must be
// refuted. Every proof takes something for granted:
//
//   - All of them: Yosys's reading of RTLIL, JSON and cells_sim.v, for
//     what the list of rtl_allow.go lets through. An
//     unknown bit of the IR is a free input for macc and bram, and 0 on
//     both sides for the system. That every register and memory has the
//     rising edge of the one clock is checked (rtl_allow.go, oneClock,
//     cutCells), as no step here has a clock any more.
//   - The system from GHDL: that GHDL writes Verilog, and Yosys reads it,
//     rightly. See the open point in docs/export.md.
//   - macc and bram compare one step from any state in which the
//     registers of the same name are equal. The start is the power-up
//     value of the registers, which the icesim section compares.
//   - The system: an asynchronous reset is sampled at the clock edge
//     (async2sync), and a register without a power-up value starts at 0,
//     the data register of a read port of a memory as well.
//   - The system is proved around its memories (memoryTop), the
//     argument is there. The two small FIFOs of the fetch unit are
//     registers.

// unboundedProof is one proof; the files are all that decides it.
type unboundedProof struct {
	equivRun
	by func(p *proofRun) (string, error)
	// refused: the list of rtl_allow.go must refuse a side.
	refused bool
}

func unboundedProofs(x *ctx) ([]unboundedProof, error) {
	var out []unboundedProof
	for _, f := range []func(*ctx) ([]unboundedProof, error){
		maccProofs, bramProofs, systemProofs,
	} {
		ps, err := f(x)
		if err != nil {
			return nil, err
		}
		out = append(out, ps...)
	}
	sum, err := checksHash(x, checkSources...)
	for i := range out {
		out[i].checks = sum
	}
	return out, err
}

// synthIR is gohard synth on a project.
func synthIR(files map[string][]byte, top string) (*rtl.Design, error) {
	all := map[string][]byte{"/w/gohard.yaml": nil}
	for _, n := range sortedKeys(files) {
		all["/w/"+n] = files[n]
	}
	e := simenv.New(simenv.Options{Dir: "/w", Files: all}).Env()
	var text, errs bytes.Buffer
	e.Transport.Stdin = simenv.NewScript(nil)
	e.Transport.Stdout, e.Transport.Stderr = &text, &errs
	if code := cli.Run(context.Background(), e, []string{"synth",
		"--top", top, "--format", "ir"}); code != 0 {
		return nil, fmt.Errorf("gohard synth: %s", tail(errs.String()+
			text.String()))
	}
	return rtl.Decode(text.Bytes())
}

// variants are the IR and the netlist of a design, and both with a
// fault.
type variants struct {
	src              []byte // of a design in one file
	ir, badIR        []byte // RTLIL
	netlist, badList []byte // JSON
	edgeList         []byte // with a register of the falling edge
	stillList        []byte // with block RAMs that no clock writes
	openList         []byte // with a LUT that needs an open pin at 0
	d, mapped        *rtl.Design
}

func newVariants(files map[string][]byte, top string,
	fault func(m *rtl.Module),
) (*variants, error) {
	d, err := synthIR(files, top)
	if err != nil {
		return nil, err
	}
	v := &variants{d: d, src: files[top+".vhd"]}
	if v.ir, err = export.RTLIL(d, export.Options{}); err != nil {
		return nil, err
	}
	bad, err := rtl.Decode(rtl.Encode(d))
	if err != nil {
		return nil, err
	}
	for _, m := range bad.Modules {
		fault(m)
	}
	if v.badIR, err = export.RTLIL(bad, export.Options{}); err != nil {
		return nil, err
	}
	if bytes.Equal(v.ir, v.badIR) {
		return nil, errors.New("the fault changes nothing")
	}
	if v.mapped, _, err = techmap.Map(d,
		techmap.Options{DSP: true}); err != nil {
		return nil, err
	}
	o := export.Options{Mapped: true,
		Texts: func(span.FileID) *span.Index { return nil }}
	if v.netlist, err = export.JSON(v.mapped, o); err != nil {
		return nil, err
	}
	broken, err := rtl.Decode(rtl.Encode(v.mapped))
	if err != nil {
		return nil, err
	}
	breakLUT(broken)
	if v.badList, err = export.JSON(broken, o); err != nil {
		return nil, err
	}
	still, err := rtl.Decode(rtl.Encode(v.mapped))
	if err != nil {
		return nil, err
	}
	noWriteClock(still)
	if v.stillList, err = export.JSON(still, o); err != nil {
		return nil, err
	}
	open, err := rtl.Decode(rtl.Encode(v.mapped))
	if err != nil {
		return nil, err
	}
	if openPin(open) {
		if v.openList, err = export.JSON(open, o); err != nil {
			return nil, err
		}
	}
	if !fallingEdge(v.mapped) {
		return nil, errors.New("the netlist has no register")
	}
	v.edgeList, err = export.JSON(v.mapped, o)
	return v, err
}

// openPin opens a pin of a LUT that was 0, and inverts what the LUT gives
// if it is 1. A pin that is open may be either.
func openPin(d *rtl.Design) bool {
	for _, c := range d.Module(d.Top).Cells {
		if c.Inst == nil || c.Inst.Of != "SB_LUT4" {
			continue
		}
		for i, p := range c.Inst.Conns {
			if p.Port != "I0" || !p.Sig.Same(rtl.C("0")) {
				continue
			}
			// The highest bit is the first, and I0 has the odd ones.
			b := []byte(c.Inst.Params[0].Bits)
			for k := 0; k < len(b); k += 2 {
				b[k] ^= 1
			}
			c.Inst.Params[0].Bits = rtl.Const(b)
			c.Inst.Conns[i].Sig = rtl.C("-")
			return true
		}
	}
	return false
}

// noWriteClock ties the write clock of every block RAM to 0.
func noWriteClock(d *rtl.Design) {
	for _, c := range d.Module(d.Top).Cells {
		if c.Inst == nil || !strings.HasPrefix(c.Inst.Of, "SB_RAM") {
			continue
		}
		for i := range c.Inst.Conns {
			if c.Inst.Conns[i].Port == "WCLK" {
				c.Inst.Conns[i].Sig = rtl.C("0")
			}
		}
	}
}

// fallingEdge gives the last register of a netlist the other edge.
func fallingEdge(d *rtl.Design) bool {
	for _, c := range slices.Backward(d.Module(d.Top).Cells) {
		if c.Inst == nil {
			continue
		}
		if s, ok := strings.CutPrefix(c.Inst.Of, "SB_DFF"); ok {
			c.Inst.Of = "SB_DFFN" + s
			if d.Module(c.Inst.Of) == nil {
				d.Modules = append(d.Modules,
					ice40.Primitive(c.Inst.Of))
			}
			return true
		}
	}
	return false
}

// yosysScript runs a script and expects it to end.
func yosysScript(dir string, tl *toolset, args ...string) error {
	yosys, err := tl.get("yosys")
	if err != nil {
		return err
	}
	out, code, err := yosys.run(dir, append([]string{"-q"}, args...)...)
	if err == nil && code != 0 {
		err = fmt.Errorf("yosys: %s", tail(out))
	}
	return err
}

// abc runs commands of the abc beside yosys.
func abc(dir string, tl *toolset, commands string) (string, error) {
	yosys, err := tl.get("yosys")
	if err != nil {
		return "", err
	}
	t := *yosys
	t.name = "yosys-abc"
	t.path = filepath.Join(filepath.Dir(t.path), t.name)
	out, _, err := t.run(dir, "-c", commands)
	return out, err
}

// A proofPort is a port that both sides of a proof must have.
type proofPort struct {
	name  string
	width int
	out   bool
}

// noFormal stops at an assumption, or any other cell of a property.
// Unlike what oneClock says, that is no refutation (see stopped).
const noFormal = `select -assert-count 0 t:$assume t:$assert t:$check ` +
	`t:$live t:$fair t:$cover t:$equiv t:$any* t:$all*
`

// onlyPorts stops unless the design has these ports and no other.
func onlyPorts(ports []proofPort) string {
	var b strings.Builder
	for _, p := range ports {
		is, not := "i", "o"
		if p.out {
			is, not = not, is
		}
		fmt.Fprintf(&b, "select -assert-count 1 %s:%s s:%d %%i "+
			"%s:%[2]s %%d\n", is, p.name, p.width, not)
	}
	fmt.Fprintf(&b, "select -assert-count %d x:*\n", len(ports))
	return b.String()
}

// readNetlist reads a mapped netlist with the models of Yosys, which
// replace its empty modules.
const readNetlist = `delete =A:blackbox
read_verilog -defer -D NO_ICE40_DEFAULT_ASSIGNMENTS +/ice40/cells_sim.v
`

// freeUnknown gives each unknown or undriven bit any value. It has to
// come before `opt -full`, which gives such a bit the value it likes: a
// LUT with an open pin passed as if the pin were 0. What the passes leave
// open after that gets any value too. For macc see maccKnown.
const freeUnknown = "setundef -undriven -anyseq\n"

// oneClock stops unless every register is one of the rising edge of
// clk. What follows it drops the clocks, and so would hide another.
const oneClock = `simplemap t:$dff
select -assert-none t:$_*DFF* t:$_DFF_P_ %d t:$*dff*
select -assert-none t:$_DFF_P_ w:clk %co1:+[C] %d
`

// stopped reports whether a script stopped at oneClock or maccKnown.
func stopped(err error) bool {
	return err != nil && strings.Contains(err.Error(),
		"selection is not empty: t:$")
}

// --- macc ---

var maccPorts = []proofPort{{"clk", 1, false}, {"clear", 1, false},
	{"en", 1, false}, {"a", 8, false}, {"b", 8, false}, {"acc", 18, true}}

// maccEquiv pairs the registers of GHDL's netlist with those of the IR
// by name; the logic between them has to be the same.
var maccEquiv = `read_rtlil ghdl.il
hierarchy -top macc; proc; flatten; opt_clean; dffunmap; opt_clean
` + oneClock + noFormal + onlyPorts(maccPorts) +
	`rename macc gold; design -stash gold
read_rtlil gohard.il
hierarchy -top macc; proc; flatten; opt_clean; dffunmap; opt_clean
` + oneClock + noFormal + onlyPorts(maccPorts) +
	`rename macc gate; design -stash gate
design -copy-from gold gold
design -copy-from gate gate
equiv_make gold gate equiv
hierarchy -top equiv
opt_clean
write_json pairs.json
equiv_struct
equiv_simple -undef
equiv_status -assert
`

// maccStep makes a combinational problem of one clock step: a pair of
// registers of the same name is one free input, and their next values
// have to be equal, as have the outputs.
const maccStep = `(* techmap_celltype = "$equiv" *)
module _eq (input A, input B, output Y);
  wire s;
  \$anyseq #(.WIDTH(1)) f (.Y(s));
  assign Y = s;
  \$assert a (.A(A ~^ B), .EN(1'b1));
endmodule
`

// maccPaired and maccFree are the two kinds of registers of maccStep.
const (
	maccPaired = `(* techmap_celltype = "$_DFF_P_" *)
module _ff (input C, input D, output Q);
  assign Q = D;
endmodule
`
	maccFree = `(* techmap_celltype = "$_DFF_P_" *)
module _ff (input C, input D, output Q);
  \$anyseq #(.WIDTH(1)) f (.Y(Q));
endmodule
`
)

// maccKnown stops if an unknown bit of the netlist has a use, or if the
// ports of a side are not maccPorts. It is a
// script of its own as one more command in maccMiter gives the nodes of
// the problem another order, in which abc found no end in 40 minutes.
var maccKnown = `read_json good.json
` + readNetlist + `hierarchy -top macc; proc; flatten; opt_clean
` + freeUnknown + `opt_clean
select -assert-none t:$anyseq
` + noFormal + onlyPorts(maccPorts) + `design -reset
read_rtlil gohard.il
hierarchy -top macc; proc; flatten
` + noFormal + onlyPorts(maccPorts)

// maccMiter: 54 pairs are all 18 bits of the sum and of its copy at the
// outputs, the two operands of 8 bits and 2 controls. A register without
// a pair has any value: those are the 14 upper bits of the accumulator
// of SB_MAC16.
const maccMiter = `read_rtlil gohard.il
hierarchy -top macc; proc; flatten; opt_clean; dffunmap; opt_clean
` + oneClock + `rename macc gold; design -stash gold
read_json good.json
` + readNetlist + `hierarchy -top macc; proc; flatten; opt -full
dffunmap; opt_clean -purge
` + oneClock + freeUnknown + `rename macc gate; design -stash gate
design -copy-from gold gold
design -copy-from gate gate
equiv_make gold gate equiv
hierarchy -top equiv
opt_clean
delete gold gate
splitnets
select -set paired t:$_DFF_P_ t:$equiv %ci2 %i
select -assert-count 108 @paired
select -assert-count 14 t:$_DFF_P_ @paired %d
select -assert-none @paired %co2 c:* %i @paired %d t:$equiv %d
techmap -map free.v t:$_DFF_P_ @paired %d
techmap -map paired.v @paired
techmap -map step.v
opt_clean
select -assert-none t:*dff* t:$equiv
select -assert-count 54 t:$assert
techmap; opt_clean; aigmap; opt_clean
delete -output o:*
write_aiger miter.aig
`

func maccProofs(x *ctx) ([]unboundedProof, error) {
	src, err := readRepo(x.root, "testdata/fpga/macc/macc.vhd")
	if err != nil {
		return nil, err
	}
	v, err := newVariants(map[string][]byte{"macc.vhd": src}, "macc",
		func(m *rtl.Module) {
			// The operands of the multiplier are the registers x and x.
			onCell(m, rtl.Macc, func(c *rtl.Cell) { c.B = c.A })
		})
	if err != nil {
		return nil, fmt.Errorf("macc: %w", err)
	}
	front := func(name, want string, ir []byte) unboundedProof {
		return unboundedProof{equivRun{name: "macc " + name, want: want,
			files: []namedFile{{"macc.vhd", src}, {"gohard.il", ir},
				{"equiv.ys", []byte(maccEquiv)}}}, proveEquivalence, false}
	}
	step := func(name, want string, list []byte) unboundedProof {
		return unboundedProof{equivRun{name: "macc " + name, want: want,
			files: []namedFile{{"gohard.il", v.ir}, {"good.json", list},
				{"step.v", []byte(maccStep)},
				{"paired.v", []byte(maccPaired)},
				{"free.v", []byte(maccFree)},
				{"known.ys", []byte(maccKnown)},
				{"miter.ys", []byte(maccMiter)}}}, proveMiter, false}
	}
	return refuse([]unboundedProof{
		front("ghdl>gohard", "PASS", v.ir),
		front("ghdl>fault", "FAIL", v.badIR),
		step("gohard>netlist", "PASS", v.netlist),
		step("gohard>fault", "FAIL", v.badList),
		step("gohard>edge", "FAIL", v.edgeList),
		step("gohard>open", "FAIL", v.openList),
	}, "edge", "open"), nil
}

// refuse marks the proofs of these faults: the list must refuse them.
func refuse(ps []unboundedProof, faults ...string) []unboundedProof {
	for i, p := range ps {
		_, what, _ := strings.Cut(p.name, ">")
		ps[i].refused = slices.Contains(faults, what)
	}
	return ps
}

func proveEquivalence(p *proofRun) (string, error) {
	dir, tl := p.dir, p.tl
	if err := yosysScript(dir, tl, "-m", "ghdl", "-p",
		"ghdl --std=08 macc.vhd -e macc; write_rtlil ghdl.il"); err != nil {
		return "", err
	}
	if err := noHighZ(dir, "ghdl.il"); err != nil {
		return "", err
	}
	if err := errors.Join(p.side("macc ir", "gohard.il"),
		p.side("macc ghdl", "ghdl.il")); err != nil {
		return "", err
	}
	err := yosysScript(dir, tl, "equiv.ys")
	if err != nil && strings.Contains(err.Error(), "unproven $equiv") {
		return "FAIL", nil
	}
	if err != nil {
		return "", err
	}
	return "PASS", p.pairs("macc ghdl", "macc ir", maccPorts)
}

// proveMiter shows that the outputs of an AIGER file are always 0. The
// multiplier makes it slow: some minutes.
func proveMiter(p *proofRun) (string, error) {
	dir, tl := p.dir, p.tl
	if err := errors.Join(p.side("macc ir", "gohard.il"),
		p.side("macc netlist", "good.json")); err != nil {
		return "", err
	}
	for _, script := range []string{"known.ys", "miter.ys"} {
		if err := yosysScript(dir, tl, script); stopped(err) {
			return "FAIL", nil
		} else if err != nil {
			return "", err
		}
	}
	// Each pair is an input, and says something about its next value.
	if n := p.registers("macc ir"); !p.refused {
		if err := p.miter(widths(maccPorts, false)+n, 0, n); err != nil {
			return "", err
		}
	}
	out, err := abc(dir, tl, "read miter.aig; orpos; strash; &get; "+
		"&syn3; &syn3; &put; prove; print_status")
	switch {
	case err != nil:
		return "", err
	case strings.Contains(out, "UNSATISFIABLE"):
		return "PASS", nil
	case strings.Contains(out, "SATISFIABLE"):
		return "FAIL", nil
	}
	return "", fmt.Errorf("yosys-abc: %s", tail(out))
}

// --- bram ---

// oneWriteClock is oneClock for the writes to memories.
const oneWriteClock = `memory_unpack
select -assert-none t:$memwr_v2 w:clk %co1:+[CLK] %d
select -assert-none t:$memwr_v2 r:CLK_ENABLE=1 r:CLK_POLARITY=1 %i %d
memory_collect
`

// bramPorts are the ports that bramQuery has.
var bramPorts = []proofPort{{"clk", 1, false}, {"we", 1, false},
	{"waddr", 9, false}, {"wdata", 8, false}, {"re", 1, false},
	{"raddr", 9, false}, {"rdata", 8, true}}

// oneMemory stops unless there is one memory, from address 0 on: the
// contents that write_smt2 gives another one are not where it has them.
const oneMemory = `select -assert-count 1 t:$mem*
select -assert-count 1 t:$mem_v2 r:OFFSET=0 %i
`

// bramSMT writes the step of the IR and of the netlist. The registers
// hold keep their names, which the invariant uses.
var bramSMT = `read_rtlil gohard.il
hierarchy -top bram; proc; flatten; memory_collect; memory_nordff
opt_clean; dffunmap; opt_clean
` + oneWriteClock + oneMemory + oneClock + noFormal + onlyPorts(bramPorts) +
	`rename bram gold
write_smt2 -wires gold.smt2
design -reset
read_json good.json
` + readNetlist + `hierarchy -top bram; proc; flatten
setattr -set keep 1 w:mem$hold*
` + noFormal + freeUnknown + `memory_collect; memory_nordff
opt -full; dffunmap; opt_clean -purge
` + oneWriteClock + oneMemory + oneClock + onlyPorts(bramPorts) + freeUnknown +
	`rename bram gate
write_smt2 -wires gate.smt2
`

// bramHead and bramQuery are an induction. The invariant relates the
// memory of the IR at any address A to the netlist: the write of the
// clock edge before is still in the registers hold (its enable, address
// and data), and every other word is in the 256 words of 16 bits of the
// RAM, two words of the design in one, a bit in every other place. The
// step assumes it for A and for the address that is read. The four
// answers: it holds at the start; the premises can be met; it holds
// after a step; and so does the equality of the outputs.
const (
	bramHead = `(set-logic ALL)
(set-option :model_validate false)
`
	bramQuery = `
(declare-const A (_ BitVec 9))
(declare-const g0 |gold_s|)
(declare-const h0 |gate_s|)
(declare-const g1 |gold_s|)
(declare-const h1 |gate_s|)
(define-fun word ((h |gate_s|) (a (_ BitVec 9))) (_ BitVec 16)
  (bvlshr (select (|gate_m mem$block.memory| h) ((_ extract 7 0) a))
    (concat #b000000000000000 ((_ extract 8 8) a))))
(define-fun ram ((h |gate_s|) (a (_ BitVec 9))) (_ BitVec 8)
  (concat ((_ extract 14 14) (word h a)) ((_ extract 12 12) (word h a))
    ((_ extract 10 10) (word h a)) ((_ extract 8 8) (word h a))
    ((_ extract 6 6) (word h a)) ((_ extract 4 4) (word h a))
    ((_ extract 2 2) (word h a)) ((_ extract 0 0) (word h a))))
(define-fun same ((g |gold_s|) (h |gate_s|) (a (_ BitVec 9))) Bool
  (= (select (|gold_m mem| g) a)
    (ite (and (|gate_n mem$hold$3| h) (= (|gate_n mem$hold| h) a))
      (|gate_n mem$hold$2| h) (ram h a))))
(define-fun output ((g |gold_s|) (h |gate_s|)) Bool
  (= (|gold_n rdata| g) (|gate_n rdata| h)))
(push 1)
(assert (and (|gold_i| g0) (|gate_i| h0) (not (same g0 h0 A))))
(check-sat)
(pop 1)
(assert (and (|gold_t| g0 g1) (|gate_t| h0 h1)
  (= (|gold_n we| g0) (|gate_n we| h0))
  (= (|gold_n waddr| g0) (|gate_n waddr| h0))
  (= (|gold_n wdata| g0) (|gate_n wdata| h0))
  (= (|gold_n re| g0) (|gate_n re| h0))
  (= (|gold_n raddr| g0) (|gate_n raddr| h0))
  (same g0 h0 A) (same g0 h0 (|gold_n raddr| g0)) (output g0 h0)))
(check-sat)
(push 1)
(assert (not (same g1 h1 A)))
(check-sat)
(pop 1)
(push 1)
(assert (not (output g1 h1)))
(check-sat)
(pop 1)
`
)

// bramGold and bramGate are what the solver has to know of the two
// besides the ports: the one memory, the register of its read port, and
// the registers around the block RAM of the netlist.
var (
	bramGold = []string{"memory mem 9 8 1 1 sync", "register rdata 8"}
	bramGate = []string{"memory mem$block.memory 8 16 1 16 sync",
		"register mem$block.RDATA_I 16", "register mem$hold 9",
		"register mem$hold$2 8", "register mem$hold$3 1",
		"register mem$hold$4 1", "register mem$hold$5 8"}
)

func bramProofs(x *ctx) ([]unboundedProof, error) {
	src, err := readRepo(x.root, "testdata/fpga/bram/bram.vhd")
	if err != nil {
		return nil, err
	}
	v, err := newVariants(map[string][]byte{"bram.vhd": src}, "bram",
		func(m *rtl.Module) {
			onCell(m, rtl.Mem, func(c *rtl.Cell) { c.Mem.Depth-- })
		})
	if err != nil {
		return nil, fmt.Errorf("bram: %w", err)
	}
	proof := func(name, want string, list []byte) unboundedProof {
		return unboundedProof{equivRun{name: "bram " + name, want: want,
			files: []namedFile{{"gohard.il", v.ir}, {"good.json", list},
				{"smt.ys", []byte(bramSMT)},
				{"query", []byte(bramHead + bramQuery)}}}, proveBRAM, false}
	}
	return refuse([]unboundedProof{
		proof("gohard>netlist", "PASS", v.netlist),
		proof("gohard>fault", "FAIL", v.badList),
		proof("gohard>edge", "FAIL", v.edgeList),
		proof("gohard>still", "FAIL", v.stillList),
		proof("gohard>open", "FAIL", v.openList),
	}, "edge", "still", "open"), nil
}

func proveBRAM(p *proofRun) (string, error) {
	dir, tl := p.dir, p.tl
	z3, err := tl.get("z3")
	if err != nil {
		return "", err
	}
	if err := errors.Join(p.side("bram ir", "gohard.il"),
		p.side("bram netlist", "good.json")); err != nil {
		return "", err
	}
	if err := yosysScript(dir, tl, "smt.ys"); stopped(err) {
		return "FAIL", nil
	} else if err != nil {
		return "", err
	}
	q := []byte(bramHead)
	for _, s := range []struct {
		file string
		has  []string
	}{{"gold.smt2", bramGold}, {"gate.smt2", bramGate}} {
		b, err := os.ReadFile(filepath.Join(dir, s.file))
		if err != nil {
			return "", err
		}
		if err := smt(s.file, b, bramPorts, s.has...); err != nil {
			return "", err
		}
		q = append(q, b...)
	}
	if err := os.WriteFile(filepath.Join(dir, "q.smt2"),
		append(q, bramQuery...), 0o644); err != nil {
		return "", err
	}
	out, _, err := z3.run(dir, "q.smt2")
	if err != nil {
		return "", err
	}
	f := strings.Fields(out)
	if len(f) != 4 || f[1] != "sat" || slices.ContainsFunc(f,
		func(s string) bool { return s != "sat" && s != "unsat" }) {
		return "", fmt.Errorf("z3: %s", tail(out))
	}
	p.given = "a memory and 8 registers, one block RAM and 43 registers"
	if f[0] == "unsat" && f[2] == "unsat" && f[3] == "unsat" {
		return "PASS", nil
	}
	return "FAIL", nil
}

// --- the system ---

// A cutMemory is a memory of the system outside its FIFOs: words of
// width bits at 2**addr addresses, all with one clock and one write
// port, or none.
type cutMemory struct {
	name               string
	at                 *regexp.Regexp // the name of its cells
	addr, width, reads int
	rom                bool
	// pins are the data pins of a block RAM that has a part of each
	// word, for the read and the write mode in the order of the bits.
	mode string
	pins []int
	// swapped: GHDL has the read ports the other way round.
	swapped bool
}

func (m cutMemory) chunks() int { return m.width / len(m.pins) }

var systemMemories = func() []cutMemory {
	all := make([]int, 16)
	for i := range all {
		all[i] = i
	}
	out := []cutMemory{
		{"imem", regexp.MustCompile(`imem_rom`), 8, 32, 1, true, "00",
			all, false},
		{"regfile", regexp.MustCompile(`regfile`), 5, 32, 2, false,
			"00", all, true},
	}
	for i := range 4 {
		out = append(out, cutMemory{fmt.Sprint("dmem", i),
			regexp.MustCompile(fmt.Sprintf(`dmem_ram_gen[\[(]%d[\])]`,
				i)), 11, 8, 1, false, "11", []int{3, 11}, false})
	}
	return out
}()

// systemRead is the part of the preparation that GHDL's netlist and the
// IR share.
//
// Unknown bits, reset values and power-up values are 0 before `opt -full`
// can give them another value: a register that always loads a constant
// would have it from the start. Only the enable of a read without a clock
// is left to it, which memory_collect sets.
const systemRead = `hierarchy -top soc; proc; flatten
memory_collect; setundef -zero -params t:$*dff*
setundef -undriven -zero; setundef -init -zero
opt -full; memory -nomap; opt -full; opt_clean
memory_map c:*fifo*; setundef -undriven -zero; setundef -init -zero
opt -full; async2sync; dffunmap; opt_clean
` + oneClock + noFormal + `rename soc side
`

const systemNetlist = `read_json cut.json
` + readNetlist + `hierarchy -top soc; proc; flatten; opt_clean
async2sync; dffunmap; opt_clean -purge
` + oneClock + `rename soc gate
write_json gate.json
`

const systemMiter = `read_json gold.json
read_json gate.json
read_verilog top.v
hierarchy -top top; proc; flatten; opt_clean -purge
setundef -undriven -zero; setundef -init -zero
techmap; opt; dffunmap; setundef -zero; aigmap; opt_clean
write_aiger -zinit miter.aig
`

// top builds the module that compares two sides, gold a and gate b.
type topModule struct {
	in, wires, body, bad []string
	conns                [2][]string
	// sides are the ports that the two must have.
	sides [2][]proofPort
	// inputs is how many bits in has.
	inputs int
}

func (t *topModule) line(f string, args ...any) {
	t.body = append(t.body, fmt.Sprintf(f, args...))
}

// port gives side s a port on a wire of its own or a shared input.
func (t *topModule) port(s int, name string, width int) string {
	w := string("ab"[s]) + "_" + name
	t.wires = append(t.wires, fmt.Sprintf("wire [%d:0] %s;", width-1, w))
	t.conns[s] = append(t.conns[s], fmt.Sprintf(".%s(%s)", name, w))
	t.sides[s] = append(t.sides[s], proofPort{name, width,
		!strings.HasSuffix(name, "RD_DATA")})
	return w
}

func (t *topModule) free(name string, width int) {
	t.in = append(t.in, fmt.Sprintf("input [%d:0] %s", width-1, name))
	t.inputs += width
}

// same demands a == b whenever the condition holds, from power-up on:
// the first clock edge writes the memories too.
func (t *topModule) same(a, b, when string) {
	t.bad = append(t.bad, fmt.Sprintf("%s && (%s) != (%s)", when, a, b))
}

func (t *topModule) text() []byte {
	var b strings.Builder
	fmt.Fprintf(&b, "module top(%s, output [%d:0] bad);\n",
		strings.Join(t.in, ", "), len(t.bad)-1)
	b.WriteString(strings.Join(t.wires, "\n") + "\n")
	b.WriteString(strings.Join(t.body, "\n") + "\n")
	for i, x := range t.bad {
		fmt.Fprintf(&b, "assign bad[%d] = %s;\n", i, x)
	}
	for s, m := range []string{"gold", "gate"} {
		fmt.Fprintf(&b, "%s u_%s(%s);\n", m, m,
			strings.Join(t.conns[s], ", "))
	}
	b.WriteString("endmodule\n")
	return []byte(b.String())
}

var systemPorts = []proofPort{
	{"clk", 1, false},
	{"rstn", 1, false},
	{"gpio_in", 4, false},
	{"uart_rx", 1, false},
	{"gpio_out", 4, true},
	{"uart_tx", 1, true},
}

// checkPorts checks that a side has just the ports of a proof:
// Yosys says nothing about one that is left out or of another width.
func checkPorts(want []proofPort, ports map[string]yosysPort) error {
	for _, p := range want {
		dir := "input"
		if p.out {
			dir = "output"
		}
		if x := ports[p.name]; x.Direction != dir ||
			len(x.Bits) != p.width {
			return fmt.Errorf("port %s is an %s of %d bits", p.name,
				x.Direction, len(x.Bits))
		}
	}
	if len(ports) != len(want) {
		return fmt.Errorf("there are the ports %q",
			sortedKeys(ports))
	}
	return nil
}

// newTop has the ports of the system on both sides.
func newTop() *topModule {
	t := &topModule{}
	for _, p := range systemPorts {
		if p.out {
			t.same(t.port(0, p.name, p.width),
				t.port(1, p.name, p.width), "1")
			continue
		}
		t.free(p.name, p.width)
		for s := range t.conns {
			t.conns[s] = append(t.conns[s], fmt.Sprintf(".%s(%s)",
				p.name, p.name))
			t.sides[s] = append(t.sides[s], p)
		}
	}
	return t
}

// memoryPorts are those that cutCells gives the memory m of side s, by
// the names of the Yosys cell.
func (t *topModule) memoryPorts(s int, m cutMemory) map[string]string {
	w := map[string]string{}
	for _, p := range memoryPins {
		if n := m.pinWidth(p); n > 0 {
			w[p] = t.port(s, m.name+"_"+p, n)
		}
	}
	return w
}

var memoryPins = []string{"RD_ADDR", "RD_EN", "RD_DATA", "WR_ADDR",
	"WR_EN", "WR_DATA"}

func (m cutMemory) pinWidth(pin string) int {
	if m.rom && pin[0] == 'W' {
		return 0
	}
	switch pin {
	case "RD_ADDR":
		return m.reads * m.addr
	case "RD_EN":
		return m.reads
	case "RD_DATA":
		return m.reads * m.width
	case "WR_ADDR":
		return m.addr
	}
	return m.width
}

func reversed(n int, f func(i int) string) string {
	var out []string
	for i := n - 1; i >= 0; i-- {
		out = append(out, f(i))
	}
	return "{" + strings.Join(out, ", ") + "}"
}

// memoryTop proves the system without its memories. Two memories with
// the same power-up contents (sameMemories) that are written alike at
// every clock edge have the same contents for ever, and what is read
// from them is the same if they are also read alike. So both sides get
// the same data, any data at all, and the proof has to show that they
// write and read alike. A read that is off keeps its data on both sides,
// so its address does not matter.
//
// GHDL counts the addresses of an array with `to` or `downto` from the
// other end than GoHard: they are inverted, but for the ROM.
func memoryTop() *topModule {
	t := newTop()
	for _, m := range systemMemories {
		a, b := t.memoryPorts(0, m), t.memoryPorts(1, m)
		inv := "~"
		if m.rom {
			inv = ""
		}
		for r := range m.reads {
			q := r
			if m.swapped {
				q = m.reads - 1 - r
			}
			data := fmt.Sprintf("%s_%d", m.name, r)
			t.free(data, m.width)
			t.line("assign %s[%d +: %d] = %s;", a["RD_DATA"],
				q*m.width, m.width, data)
			t.line("assign %s[%d +: %d] = %s;", b["RD_DATA"],
				r*m.width, m.width, data)
			on := fmt.Sprintf("%s[%d]", b["RD_EN"], r)
			t.same(fmt.Sprintf("%s[%d]", a["RD_EN"], q), on, "1")
			t.same(fmt.Sprintf("%s%s[%d +: %d]", inv, a["RD_ADDR"],
				q*m.addr, m.addr), fmt.Sprintf("%s[%d +: %d]",
				b["RD_ADDR"], r*m.addr, m.addr), on)
		}
		if m.rom {
			continue
		}
		t.same(a["WR_EN"], b["WR_EN"], "1")
		t.same("~"+a["WR_ADDR"], b["WR_ADDR"], "|"+b["WR_EN"])
		t.same(a["WR_DATA"]+" & "+b["WR_EN"],
			b["WR_DATA"]+" & "+b["WR_EN"], "1")
	}
	return t
}

// blockPins are the pins of SB_RAM40_4K but for the clocks.
var blockPins = []struct {
	name  string
	width int
}{{"RADDR", 11}, {"RCLKE", 1}, {"RDATA", 16}, {"RE", 1}, {"WADDR", 11},
	{"WCLKE", 1}, {"WDATA", 16}, {"WE", 1}, {"MASK", 16}}

// blockTop is memoryTop for the netlist, where a memory is a number of
// block RAMs. A block that reads the address it writes gives neither the
// old nor the new word, but the design wants the old one. So the mapper
// writes one clock edge later than the design, and a read of what waits
// to be written gives that and not the RAM. For the blocks to be the
// memory of the IR, the proof shows that
//
//   - the write pins have the write of the IR one edge later (we, wa,
//     wd), and no pin of MASK keeps a bit of it out;
//   - the read pins have the address of the IR.
//
// Then the memory of the IR is at every edge that of the blocks with the
// waiting write put in, and what the IR reads is the waiting data if the
// address was that (hit, held), else the data of the block. That is what
// the IR gets here. The data of a block after a collision is thus free,
// and the netlist must not show it.
func blockTop() *topModule {
	t := newTop()
	for _, m := range systemMemories {
		a := t.memoryPorts(0, m)
		n := m.chunks()
		wide := func(addr string) string {
			return fmt.Sprintf("{%d'b0, %s}", 12-m.addr, addr)
		}
		w := "w_" + m.name
		if !m.rom {
			t.line("reg %s_we = 0; reg [%d:0] %s_wa = 0; "+
				"reg [%d:0] %s_wd = 0;", w, m.addr-1, w, m.width-1, w)
			t.line("always @(posedge clk) begin %s_we <= %s[0]; "+
				"%s_wa <= %s; %s_wd <= %s; end", w, a["WR_EN"], w,
				a["WR_ADDR"], w, a["WR_DATA"])
			t.same(a["WR_EN"], fmt.Sprintf("{%d{%s[0]}}", m.width,
				a["WR_EN"]), "1")
		}
		for r := range m.reads {
			addr := fmt.Sprintf("%s[%d +: %d]", a["RD_ADDR"], r*m.addr,
				m.addr)
			on := fmt.Sprintf("%s[%d]", a["RD_EN"], r)
			var data []string
			for i := range n {
				b := fmt.Sprintf("%s_%d", m.name, r*n+i)
				for _, p := range blockPins {
					if p.name == "RDATA" {
						t.free("r_"+b, 16)
						t.conns[1] = append(t.conns[1], fmt.Sprintf(
							".%s_RDATA(r_%s)", b, b))
						t.sides[1] = append(t.sides[1],
							proofPort{b + "_RDATA", 16, false})
						continue
					}
					t.port(1, b+"_"+p.name, p.width)
				}
				data = slices.Insert(data, 0, reversed(len(m.pins),
					func(k int) string {
						return fmt.Sprintf("r_%s[%d]", b, m.pins[k])
					}))
				b = "b_" + b
				t.same(on, b+"_RCLKE & "+b+"_RE", "1")
				t.same(wide(addr), b+"_RADDR", on)
				if m.rom {
					t.same(b+"_WCLKE & "+b+"_WE", "1'b0", "1")
					continue
				}
				t.same(w+"_we", b+"_WCLKE & "+b+"_WE", "1")
				t.same(wide(w+"_wa"), b+"_WADDR", w+"_we")
				t.same(fmt.Sprintf("%s_wd[%d +: %d]", w,
					i*len(m.pins), len(m.pins)), reversed(len(m.pins),
					func(k int) string {
						return fmt.Sprintf("%s_WDATA[%d]", b, m.pins[k])
					}), w+"_we")
				if m.mode == "00" {
					t.same(b+"_MASK", "16'b0", w+"_we")
				}
			}
			out := fmt.Sprintf("%s[%d +: %d]", a["RD_DATA"], r*m.width,
				m.width)
			block := "{" + strings.Join(data, ", ") + "}"
			if m.rom {
				t.line("assign %s = %s;", out, block)
				continue
			}
			hit := fmt.Sprintf("h_%s_%d", m.name, r)
			t.line("reg %s = 0; reg [%d:0] %s_d = 0;", hit, m.width-1,
				hit)
			t.line("always @(posedge clk) if (%s) begin %s <= %s_we && "+
				"%s_wa == %s; %s_d <= %s_wd; end", on, hit, w, w, addr,
				hit, w)
			t.line("assign %s = %s ? %s_d : %s;", out, hit, hit, block)
		}
	}
	return t
}

// yosysModule is the part of a JSON netlist that cutting needs; what it
// does not know stays as it is.
type yosysModule struct {
	Attributes json.RawMessage            `json:"attributes,omitempty"`
	Defaults   json.RawMessage            `json:"parameter_default_values,omitempty"`
	Ports      map[string]yosysPort       `json:"ports"`
	Cells      map[string]json.RawMessage `json:"cells"`
	Memories   json.RawMessage            `json:"memories,omitempty"`
	Netnames   map[string]json.RawMessage `json:"netnames"`
}

type yosysPort struct {
	Direction string `json:"direction"`
	Bits      []any  `json:"bits"`
}

type yosysCell struct {
	Type        string           `json:"type"`
	Parameters  map[string]any   `json:"parameters"`
	Connections map[string][]any `json:"connections"`
}

// off reports whether one of the pins that c has is always 0.
func (c yosysCell) off(pins ...string) bool {
	return slices.ContainsFunc(pins, func(p string) bool {
		bits, ok := c.Connections[p]
		return ok && !slices.ContainsFunc(bits, func(b any) bool {
			return b != "0"
		})
	})
}

// cutCells takes the cells that name accepts out of the only module with
// cells of a JSON netlist, and makes their pins ports called <name>_<pin>.
// It returns the cells by name.
func cutCells(text []byte, pins []string, data string,
	name func(cell string, c yosysCell) (string, bool),
) ([]byte, map[string]yosysCell, error) {
	var file struct {
		Creator string                 `json:"creator"`
		Modules map[string]yosysModule `json:"modules"`
	}
	if err := json.Unmarshal(text, &file); err != nil {
		return nil, nil, err
	}
	cut := map[string]yosysCell{}
	for _, top := range sortedKeys(file.Modules) {
		mod := file.Modules[top]
		if len(mod.Cells) == 0 {
			continue // a primitive
		}
		if err := checkPorts(systemPorts, mod.Ports); err != nil {
			return nil, nil, err
		}
		clk := mod.Ports["clk"].Bits
		for _, id := range sortedKeys(mod.Cells) {
			var c yosysCell
			if err := json.Unmarshal(mod.Cells[id], &c); err != nil {
				return nil, nil, err
			}
			n, ok := name(id, c)
			if !ok {
				continue
			}
			if _, twice := cut[n]; twice {
				return nil, nil, fmt.Errorf("two memories are %s", n)
			}
			cut[n] = c
			delete(mod.Cells, id)
			for _, p := range sortedKeys(c.Connections) {
				if strings.HasSuffix(p, "CLK") {
					for _, b := range c.Connections[p] {
						if len(clk) != 1 || b != clk[0] &&
							(p[0] != 'W' || !c.off("WE", "WR_EN")) {
							return nil, nil, fmt.Errorf("%s has another "+
								"clock", n)
						}
					}
				}
			}
			for _, p := range pins {
				bits := c.Connections[p]
				if len(bits) == 0 {
					continue
				}
				dir := "output"
				if p == data {
					dir = "input"
				}
				mod.Ports[n+"_"+p] = yosysPort{dir, bits}
				net, err := json.Marshal(map[string]any{"bits": bits,
					"hide_name": 0, "attributes": map[string]any{}})
				if err != nil {
					return nil, nil, err
				}
				mod.Netnames[n+"_"+p] = net
			}
		}
	}
	out, err := json.Marshal(file)
	return out, cut, err
}

// cutMemories cuts the memories out. The top module compares memoryPins
// alone, so nothing else may do anything, and Yosys would fit a pin of
// another width without a word.
func cutMemories(text []byte) ([]byte, map[string]yosysCell, error) {
	out, cut, err := cutCells(text, memoryPins, "RD_DATA",
		func(cell string, c yosysCell) (string, bool) {
			if c.Type != "$mem_v2" {
				return "", false
			}
			for _, m := range systemMemories {
				if m.at.MatchString(cell) {
					return m.name, true
				}
			}
			return cell, true // sameMemories refuses it
		})
	if err == nil && len(cut) != len(systemMemories) {
		err = fmt.Errorf("the system has the memories %q",
			sortedKeys(cut))
	}
	for _, m := range systemMemories {
		if c := cut[m.name]; err == nil {
			err = m.onlyPins(c)
		}
	}
	return out, cut, err
}

// onlyPins checks that c has the pins of m and no reset of a read port.
func (m cutMemory) onlyPins(c yosysCell) error {
	for _, p := range memoryPins {
		if n := len(c.Connections[p]); n != m.pinWidth(p) {
			return fmt.Errorf("%s: %s has %d bits", m.name, p, n)
		}
	}
	for _, p := range []string{"RD_ARST", "RD_SRST"} {
		if !c.off(p) {
			return fmt.Errorf("%s: %s is in use", m.name, p)
		}
	}
	return nil
}

var blockName = regexp.MustCompile(`\$block(?:\$(\d+))?$`)

func cutBlocks(text []byte) ([]byte, map[string]yosysCell, error) {
	var pins []string
	for _, p := range blockPins {
		pins = append(pins, p.name)
	}
	out, cut, err := cutCells(text, pins, "RDATA",
		func(cell string, c yosysCell) (string, bool) {
			g := blockName.FindStringSubmatch(cell)
			if c.Type != "SB_RAM40_4K" {
				return "", false
			}
			for _, m := range systemMemories {
				if g != nil && m.at.MatchString(cell) {
					i, _ := strconv.Atoi("0" + g[1])
					return fmt.Sprintf("%s_%d", m.name, max(i, 1)-1),
						true
				}
			}
			return cell, true
		})
	want := 0
	for _, m := range systemMemories {
		want += m.reads * m.chunks()
	}
	if err == nil && len(cut) != want {
		err = fmt.Errorf("the netlist has the blocks %q", sortedKeys(cut))
	}
	return out, cut, err
}

func zeroForX(v any) string {
	return strings.ReplaceAll(fmt.Sprint(v), "x", "0")
}

// sameMemories compares what memoryTop takes for granted: the kind of
// the memories and their contents. b may leave contents open.
func sameMemories(a, b map[string]yosysCell) error {
	for _, m := range systemMemories {
		x, y := a[m.name].Parameters, b[m.name].Parameters
		if len(x) == 0 || len(x) != len(y) {
			return fmt.Errorf("no memory %s on both sides", m.name)
		}
		for _, p := range sortedKeys(x) {
			if p == "MEMID" || p == "INIT" && !m.rom &&
				strings.Trim(fmt.Sprint(y[p]), "x") == "" {
				continue
			}
			// The register of a read port starts at 0 as well.
			if p == "RD_INIT_VALUE" && zeroForX(x[p]) == zeroForX(y[p]) {
				continue
			}
			if x[p] != y[p] {
				return fmt.Errorf("%s: %s is %.99v and %.99v", m.name, p,
					x[p], y[p])
			}
		}
	}
	return nil
}

// sameContents compares the blocks of the ROM with it, and the shape of
// all blocks with what blockTop takes for granted.
func sameContents(mem, blocks map[string]yosysCell) error {
	for _, m := range systemMemories {
		init := fmt.Sprint(mem[m.name].Parameters["INIT"])
		if !m.rom && strings.Trim(init, "x") != "" {
			return fmt.Errorf("%s has contents", m.name)
		}
		for _, p := range [][2]string{{"RD_CLK_ENABLE", "1"},
			{"RD_CLK_POLARITY", "1"}, {"RD_TRANSPARENCY_MASK", "0"},
			{"RD_COLLISION_X_MASK", "0"}, {"WR_CLK_ENABLE", "1"},
			{"WR_CLK_POLARITY", "1"}, {"OFFSET", "0"},
			{"RD_WIDE_CONTINUATION", "0"}, {"WR_WIDE_CONTINUATION", "0"},
			{"RD_INIT_VALUE", "x"}} {
			if m.rom && p[0][0] == 'W' {
				continue
			}
			s := fmt.Sprint(mem[m.name].Parameters[p[0]])
			if s == "" || strings.Trim(s, p[1]) != "" {
				return fmt.Errorf("%s: %s is %q", m.name, p[0], s)
			}
		}
		for i := range m.reads * m.chunks() {
			p := blocks[fmt.Sprintf("%s_%d", m.name, i)].Parameters
			for _, k := range []string{"READ_MODE", "WRITE_MODE"} {
				s := strings.TrimLeft(fmt.Sprint(p[k]), "0")
				if s != strings.TrimLeft(m.mode, "0") {
					return fmt.Errorf("block %d of %s: %s is %q", i,
						m.name, k, s)
				}
			}
			for a := 0; m.rom && a < 1<<m.addr; a++ {
				// The leftmost bit of a parameter is the highest.
				bits := fmt.Sprint(p[fmt.Sprintf("INIT_%X", a/16)])
				want := (a*m.chunks() + i) * 16
				if len(bits) != 256 || len(init) != m.width<<m.addr ||
					bits[240-a%16*16:][:16] !=
						init[len(init)-16-want:][:16] {
					return fmt.Errorf("block %d of %s differs at %d", i,
						m.name, a)
				}
			}
		}
	}
	return nil
}

func systemProofs(x *ctx) ([]unboundedProof, error) {
	d := x.fpga("soc")
	if d.Name == "" || !d.present(x) {
		return nil, nil // checkUnbounded knows that they are missing
	}
	files, order, err := d.projectFiles(x)
	if err != nil {
		return nil, err
	}
	var sources []namedFile
	for _, n := range order {
		if path.Ext(n) == ".vhd" && !strings.Contains(n, "_tb") {
			sources = append(sources, namedFile{n, files[n]})
		}
	}
	v, err := newVariants(files, "soc", func(m *rtl.Module) {
		onCell(m, rtl.Sub, func(c *rtl.Cell) { c.Kind = rtl.Add })
	})
	if err != nil {
		return nil, fmt.Errorf("soc: %w", err)
	}
	front := func(name, want string, ir []byte) unboundedProof {
		return unboundedProof{equivRun{name: "soc " + name, want: want,
			files: append([]namedFile{{"gohard.il", ir},
				{"side.ys", []byte(systemRead)},
				{"top.v", memoryTop().text()},
				{"miter.ys", []byte(systemMiter)}}, sources...)},
			proveSystemIR, false}
	}
	back := func(name, want string, list []byte) unboundedProof {
		return unboundedProof{equivRun{name: "soc " + name, want: want,
			files: []namedFile{{"gohard.il", v.ir}, {"good.json", list},
				{"side.ys", []byte(systemRead)},
				{"gate.ys", []byte(systemNetlist)},
				{"top.v", blockTop().text()},
				{"miter.ys", []byte(systemMiter)}}}, proveSystemNetlist,
			false}
	}
	return refuse([]unboundedProof{
		front("ghdl>gohard", "PASS", v.ir),
		front("ghdl>fault", "FAIL", v.badIR),
		back("gohard>netlist", "PASS", v.netlist),
		back("gohard>fault", "FAIL", v.badList),
		back("gohard>edge", "FAIL", v.edgeList),
	}, "edge"), nil
}

// systemSide reads one side with Yosys and cuts its memories out.
func systemSide(dir string, tl *toolset, read, module string) (
	map[string]yosysCell, error,
) {
	file := module + ".json"
	if err := yosysScript(dir, tl, "-p", read+"; script side.ys; "+
		"rename side "+module+"; write_json "+file); err != nil {
		return nil, err
	}
	b, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return nil, err
	}
	b, cut, err := cutMemories(b)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", module, err)
	}
	return cut, os.WriteFile(filepath.Join(dir, file), b, 0o644)
}

func proveSystemIR(p *proofRun) (string, error) {
	dir, tl := p.dir, p.tl
	ghdl, err := tl.get("ghdl")
	if err != nil {
		return "", err
	}
	core, err := filepath.Glob(filepath.Join(dir, "core", "*.vhd"))
	if err != nil {
		return "", err
	}
	slices.Sort(core)
	for _, args := range [][]string{
		append(append([]string{"-i", "--std=08", "--work=neorv32"},
			core...), "neorv32_imem_image.vhd"),
		{"-i", "--std=08", "soc.vhd"},
		{"-m", "--std=08", "soc"},
		{"--synth", "--std=08", "--no-formal", "--out=verilog", "soc"},
	} {
		out, code, err := ghdl.run(dir, args...)
		if err == nil && code != 0 {
			err = fmt.Errorf("ghdl: %s", tail(out))
		}
		if err != nil {
			return "", err
		}
		// Notes of GHDL come before the text of the design.
		if i := strings.Index("\n"+out, "\nmodule "); i >= 0 {
			if err := os.WriteFile(filepath.Join(dir, "ghdl.v"),
				[]byte(out[i:]), 0o644); err != nil {
				return "", err
			}
		}
	}
	if err := noHighZ(dir, "ghdl.v"); err != nil {
		return "", err
	}
	// The list reads what the proof reads. Without hierarchy, Yosys has
	// not yet fitted an instance to its module.
	if err := yosysScript(dir, tl, "-p", "read_verilog ghdl.v; proc; "+
		"memory_collect; write_rtlil ghdl.il"); err != nil {
		return "", err
	}
	if err := errors.Join(p.side("soc ir", "gohard.il"),
		p.side("soc ghdl", "ghdl.il")); err != nil {
		return "", err
	}
	a, err := systemSide(dir, tl, "read_rtlil ghdl.il", "gold")
	if err != nil {
		return "", err
	}
	b, err := systemSide(dir, tl, "read_rtlil gohard.il", "gate")
	if err != nil {
		return "", err
	}
	if err := sameMemories(a, b); err != nil {
		return "", err
	}
	top := memoryTop()
	if err := errors.Join(
		p.systemGiven(top, 0, "gold.json", "soc ghdl", true, irConstants),
		p.systemGiven(top, 1, "gate.json", "soc ir", true, irConstants),
	); err != nil {
		return "", err
	}
	return p.system(top)
}

// irConstants are the constant pins of the memories of the system: it
// reads the registers at every clock edge, and half of the ROM.
var irConstants = map[string]string{"regfile_RD_EN": "11",
	"imem_RD_ADDR": "0......."}

func proveSystemNetlist(p *proofRun) (string, error) {
	dir, tl := p.dir, p.tl
	if err := errors.Join(p.side("soc ir", "gohard.il"),
		p.side("soc netlist", "good.json")); err != nil {
		return "", err
	}
	mem, err := systemSide(dir, tl, "read_rtlil gohard.il", "gold")
	if err != nil {
		return "", err
	}
	b, err := os.ReadFile(filepath.Join(dir, "good.json"))
	if err != nil {
		return "", err
	}
	b, blocks, err := cutBlocks(b)
	if err != nil {
		return "", err
	}
	if err := sameContents(mem, blocks); err != nil {
		return "", err
	}
	if err := os.WriteFile(filepath.Join(dir, "cut.json"), b,
		0o644); err != nil {
		return "", err
	}
	if err := yosysScript(dir, tl, "gate.ys"); stopped(err) {
		return "FAIL", nil
	} else if err != nil {
		return "", err
	}
	fixed, err := constants(b)
	if err != nil {
		return "", err
	}
	top := blockTop()
	if err := errors.Join(
		p.systemGiven(top, 0, "gold.json", "soc ir", true, irConstants),
		p.systemGiven(top, 1, "gate.json", "soc netlist", false, fixed),
	); err != nil {
		return "", err
	}
	return p.system(top)
}

// system shows by induction over signals that are equal in all
// reachable states (scorr) that no output of the miter is ever 1. A
// fault is looked for in the first 20 clock cycles.
func (p *proofRun) system(top *topModule) (string, error) {
	dir, tl := p.dir, p.tl
	if err := yosysScript(dir, tl, "miter.ys"); err != nil {
		return "", err
	}
	if err := p.miter(top.inputs, len(top.bad), 0); err != nil {
		return "", err
	}
	out, err := abc(dir, tl, "read miter.aig; scorr; dprove -F 20; "+
		"print_status")
	switch {
	case p.hunt != "" && errors.Is(err, errLimit):
	case err != nil:
		return "", err
	case strings.Contains(out, "UNSATISFIABLE"):
		return "PASS", nil
	case strings.Contains(out, "SATISFIABLE"),
		strings.Contains(out, "was asserted in frame"):
		return "FAIL", nil
	}
	if p.hunt != "" {
		if out, err = abc(dir, tl, p.hunt); err != nil {
			return "", err
		}
		if strings.Contains(out, "was asserted in frame") {
			return "FAIL", nil
		}
	}
	return "", fmt.Errorf("yosys-abc: %s", tail(out))
}

// --- the recording ---

func recordUnbounded(x *ctx, tl *toolset) ([]byte, error) {
	if !x.fpga("soc").present(x) {
		return nil, errors.New("the submodule testdata/neorv32 is " +
			"not checked out")
	}
	ps, err := unboundedProofs(x)
	if err != nil {
		return nil, err
	}
	yosys, err := tl.get("yosys")
	if err != nil {
		return nil, err
	}
	z3, err := tl.get("z3")
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s with its abc, z3 %s\n# design, "+
		"gold>gate, sha256, verdict\n", yosys.version, z3.version)
	for _, p := range ps {
		verdict, given, err := p.prove(tl)
		if err == nil && verdict != p.want {
			err = fmt.Errorf("%s, want %s", verdict, p.want)
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", p.name, err)
		}
		fmt.Fprintln(&b, p.name, p.hash(), verdict)
		if given != "" {
			fmt.Fprintln(&b, "#", given)
		}
	}
	return b.Bytes(), nil
}

// highZ is a constant with a z in RTLIL, Verilog or the JSON of Yosys;
// the list of rtl_allow.go finds one in a parameter.
var highZ = regexp.MustCompile(`\d's?[01x-]*z|"z"|` +
	`'[sS]?[bodhBODH][0-9a-fA-FxX_]*[zZ?]`)

// noHighZ checks a netlist that GHDL wrote for a proof.
func noHighZ(dir, name string) error {
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err == nil && highZ.Match(b) {
		err = fmt.Errorf("%s has a z", name)
	}
	return err
}

// prove returns the verdict, and what the solver was given or why the list
// refused it.
func (p unboundedProof) prove(tl *toolset) (string, string, error) {
	return p.run(&proofRun{tl: tl, refused: p.refused})
}

func (p unboundedProof) run(run *proofRun) (string, string, error) {
	files, order := map[string][]byte{}, []string(nil)
	for _, f := range p.files {
		// setundef leaves a z alone, and what reads it is then not free.
		if e := path.Ext(f.name); (e == ".il" || e == ".json") &&
			highZ.Match(f.data) {
			return "", "", fmt.Errorf("%s has a z", f.name)
		}
		files[f.name], order = f.data, append(order, f.name)
	}
	w, err := newWorkDir(files, order)
	if err != nil {
		return "", "", err
	}
	defer w.close()
	run.dir = w.dir
	verdict, err := p.by(run)
	if err == nil && p.refused != (run.why != "") {
		err = errors.New("the list of rtl_allow.go refuses nothing")
	}
	if p.refused {
		return verdict, "refused: " + run.why, err
	}
	return verdict, run.given, err
}

func checkUnbounded(x *ctx, data []byte) []string {
	ps, err := unboundedProofs(x)
	if err != nil {
		return []string{err.Error()}
	}
	var runs []equivRun
	for _, p := range ps {
		runs = append(runs, p.equivRun)
	}
	if !x.fpga("soc").present(x) {
		// Without the submodule only the other designs can be checked.
		var kept []string
		for l := range strings.Lines(string(data)) {
			if !strings.HasPrefix(l, "soc ") {
				kept = append(kept, l)
			}
		}
		data = []byte(strings.Join(kept, ""))
	}
	return checkProofs(runs, data)
}

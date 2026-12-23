package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
)

// This file is the list of what a design may contain that goes into the
// proofs of rtl_unbounded.go and into those of rtl_slice.go for GHDL's
// netlist. Yosys and its scripts leave out, choose or ignore a lot of
// things without a word, and a proof of what is left says nothing about
// the rest. So a design is read here first, and what is not on the list is
// refused with its name:
//
//	R1  Cells: only the types of cellRules, each with just the pins and
//	    parameters there, of that width, direction and form. There is no
//	    property, no process, no black box, no latch, no tristate buffer.
//	R2  Ports: those of the proof and no other, by name, width and
//	    direction; an instance connects every port of its module.
//	R3  Every bit that is read, and every bit of an output, has one
//	    driver, and no bit has two. There is no loop of names.
//	R4  Constants are 0 and 1. x is allowed only where docs/export.md
//	    gives it a meaning (sideRule.x, the contents of a RAM, the reset
//	    and start of a read port, the start of a register), z nowhere.
//	R5  Every register, memory and block RAM has the rising edge of the
//	    input clk, through all levels of the hierarchy.
//	R6  Memories: those of the proof, each with its size, from address 0
//	    on, and its ports, which are plain: no wide port, no reset, no
//	    transparency.
//	R7  Attributes: only names of allowedAttrs, which no pass of a script
//	    acts on; init only on a register where the proof begins at
//	    power-up; top only on the top.
//	R8  Every module but the top has an instance, and a model of a cell of
//	    the iCE40 is empty: Yosys's own takes its place.
//	R9  The selects of a $pmux exclude each other: Yosys may take any
//	    value for two at once. The index of a $shiftx stays inside its A:
//	    Yosys may take any value for a bit outside.
//	R10 The file holds nothing that the reader here has lost: written
//	    again, RTLIL of GoHard is the same text, and JSON follows its
//	    schema and has no key twice.
//
// The passes of the scripts that can choose or drop something, and the
// rule that makes each harmless:
//
//	delete =A:blackbox  R8: there is nothing in what goes.
//	hierarchy, flatten  R2, R8: no port is left out or fitted, no module
//	    is a black box; keep_hierarchy would be refused (R7).
//	proc  R1: GoHard writes no process. Of GHDL's Verilog the list reads
//	    what is left after it: a latch would be a cell there.
//	setundef  R3, R4: it meets an x only where the documents say what it
//	    means. The bits that the models of Yosys leave open are its own.
//	opt, opt -full, opt_clean, clean  They choose for x and for undriven
//	    bits (R3, R4), for two selects of a $pmux and for bits outside of
//	    the A of a $shiftx (R9), and drop what no
//	    output reads: a property would be that (R1). What a register does
//	    before its first load is given (init) or 0 (systemRead).
//	opt_clean -purge, rename, splitnets  Names only (R2 has the ports).
//	dffunmap, simplemap, async2sync, techmap, aigmap  Exact for cells of
//	    known type with constant polarities (R1, R5).
//	memory_collect, memory_nordff, memory_map, memory -nomap  Exact for
//	    plain ports of one clock (R5, R6).
//	write_smt2  It ignores OFFSET, and wide ports (R6); x and undriven
//	    bits are free there (R3, R4).
//	write_aiger -zinit  A register starts at 0 or its init (R7).
//	equiv_make, equiv_struct, equiv_simple  They pair by name; a name that
//	    only one side has is no pair, see rtl_given.go.
//	scorr, dprove, prove, &syn3, orpos  abc has the AIGER file, whose
//	    outputs and inputs rtl_given.go counts.

// A cellRule is a line of cellRules.
type cellRule struct {
	pins   []pinRule
	params []paramRule
}

type pinRule struct {
	name, width string
	out         bool
}

type paramRule struct{ name, form string }

// cellRules lists the cells: those of the netlists and the IR of macc, bram
// and the system and of the netlists that GHDL makes of them. After the
// type come the inputs, `>` and the outputs, `|` and the parameters. A
// width is a number, a parameter, or two parameters with * or ^ (2 to the
// power of the second). The forms of a parameter are:
//
//	n   a number from 1 on
//	b   0 or 1, of any width
//	m   0 or 1 for each port of a memory
//	vW  a constant of W bits of 0 and 1; xW may also have x
//	s   a text
//	=N  the number N
//	#B  just these bits
//	z   any number of 0; X any number of x, or of 0 where it is a start
const cellRules = `
$not A=A_WIDTH > Y=Y_WIDTH | A_SIGNED=b A_WIDTH=n Y_WIDTH=n
$logic_not A=A_WIDTH > Y=Y_WIDTH | A_SIGNED=b A_WIDTH=n Y_WIDTH=n
$reduce_or A=A_WIDTH > Y=Y_WIDTH | A_SIGNED=b A_WIDTH=n Y_WIDTH=n
$reduce_bool A=A_WIDTH > Y=Y_WIDTH | A_SIGNED=b A_WIDTH=n Y_WIDTH=n
$and *
$or *
$xor *
$add *
$sub *
$mul *
$eq *
$ne *
$lt *
$shiftx *
$mux A=WIDTH B=WIDTH S=1 > Y=WIDTH | WIDTH=n
$pmux A=WIDTH B=WIDTH*S_WIDTH S=S_WIDTH > Y=WIDTH | WIDTH=n S_WIDTH=n
$bmux A=WIDTH^S_WIDTH S=S_WIDTH > Y=WIDTH | WIDTH=n S_WIDTH=n
$dff CLK=1 D=WIDTH > Q=WIDTH | CLK_POLARITY==1 WIDTH=n
$dffe CLK=1 D=WIDTH EN=1 > Q=WIDTH | CLK_POLARITY==1 EN_POLARITY=b WIDTH=n
$adff CLK=1 D=WIDTH ARST=1 > Q=WIDTH | CLK_POLARITY==1 ARST_POLARITY=b
  ARST_VALUE=vWIDTH WIDTH=n
$adffe CLK=1 D=WIDTH ARST=1 EN=1 > Q=WIDTH | CLK_POLARITY==1 ARST_POLARITY=b
  ARST_VALUE=vWIDTH EN_POLARITY=b WIDTH=n
$sdff CLK=1 D=WIDTH SRST=1 > Q=WIDTH | CLK_POLARITY==1 SRST_POLARITY=b
  SRST_VALUE=vWIDTH WIDTH=n
$sdffe CLK=1 D=WIDTH SRST=1 EN=1 > Q=WIDTH | CLK_POLARITY==1 SRST_POLARITY=b
  SRST_VALUE=vWIDTH EN_POLARITY=b WIDTH=n
$macc_v2 A=8 B=8 C=18 > Y=18 | ADDEND_NEGATED=#0 A_SIGNED=#1 A_WIDTHS==8
  B_SIGNED=#1 B_WIDTHS==8 C_SIGNED=#1 C_WIDTHS==18 NADDENDS==1 NPRODUCTS==1
  PRODUCT_NEGATED=#0 Y_WIDTH==18
$mem_v2 RD_CLK=RD_PORTS RD_EN=RD_PORTS RD_ARST=RD_PORTS RD_SRST=RD_PORTS
  RD_ADDR=RD_PORTS*ABITS WR_CLK=WR_PORTS WR_EN=WR_PORTS*WIDTH
  WR_ADDR=WR_PORTS*ABITS WR_DATA=WR_PORTS*WIDTH > RD_DATA=RD_PORTS*WIDTH |
  MEMID=s SIZE=n WIDTH=n ABITS=n RD_PORTS=n WR_PORTS=b OFFSET==0 INIT=I
  RD_CLK_ENABLE=m RD_CLK_POLARITY=m RD_CE_OVER_SRST=m RD_COLLISION_X_MASK=z
  RD_TRANSPARENCY_MASK=z RD_WIDE_CONTINUATION=z RD_ARST_VALUE=X
  RD_SRST_VALUE=X RD_INIT_VALUE=X WR_CLK_ENABLE=m WR_CLK_POLARITY=m
  WR_PRIORITY_MASK=z WR_WIDE_CONTINUATION=z
SB_DFF C=1 D=1 > Q=1
SB_DFFE C=1 D=1 E=1 > Q=1
SB_DFFR C=1 D=1 R=1 > Q=1
SB_DFFSR C=1 D=1 R=1 > Q=1
SB_DFFS C=1 D=1 S=1 > Q=1
SB_DFFER C=1 D=1 E=1 R=1 > Q=1
SB_DFFES C=1 D=1 E=1 S=1 > Q=1
SB_DFFESR C=1 D=1 E=1 R=1 > Q=1
SB_LUT4 I0=1 I1=1 I2=1 I3=1 > O=1 | LUT_INIT=v16
SB_CARRY CI=1 I0=1 I1=1 > CO=1
SB_RAM40_4K RCLK=1 RCLKE=1 RE=1 RADDR=11 WCLK=1 WCLKE=1 WE=1 WADDR=11 MASK=16
  WDATA=16 > RDATA=16 | READ_MODE=M WRITE_MODE=M INIT_0=v256 INIT_1=v256
  INIT_2=v256 INIT_3=v256 INIT_4=v256 INIT_5=v256 INIT_6=v256 INIT_7=v256
  INIT_8=v256 INIT_9=v256 INIT_A=v256 INIT_B=v256 INIT_C=v256 INIT_D=v256
  INIT_E=v256 INIT_F=v256
SB_MAC16 CLK=1 CE=1 A=16 B=16 C=16 D=16 AHOLD=1 BHOLD=1 CHOLD=1 DHOLD=1
  IRSTTOP=1 IRSTBOT=1 ORSTTOP=1 ORSTBOT=1 OLOADTOP=1 OLOADBOT=1 ADDSUBTOP=1
  ADDSUBBOT=1 OHOLDTOP=1 OHOLDBOT=1 CI=1 ACCUMCI=1 SIGNEXTIN=1 > O=32 |
  A_SIGNED=#1 B_SIGNED=#1 NEG_TRIGGER=#0 TOPADDSUB_LOWERINPUT=#10
  TOPADDSUB_CARRYSELECT=#10 TOPOUTPUT_SELECT=#01 BOTADDSUB_LOWERINPUT=#10
  BOTOUTPUT_SELECT=#01
`

// twoInputs is what * stands for.
const twoInputs = `A=A_WIDTH B=B_WIDTH > Y=Y_WIDTH | ` +
	`A_SIGNED=b B_SIGNED=b A_WIDTH=n B_WIDTH=n Y_WIDTH=n`

// moreOutputs are the outputs of a model that a netlist may not use: a
// cell without them is as it would be in Yosys's own model.
var moreOutputs = map[string][]string{
	"SB_MAC16": {"CO", "ACCUMCO", "SIGNEXTOUT"},
}

var allowedCells = func() map[string]cellRule {
	out := map[string]cellRule{}
	// A line that begins with a blank goes on with the one before.
	text := strings.ReplaceAll(strings.TrimSpace(cellRules), "\n  ", " ")
	for l := range strings.Lines(text) {
		typ, rest, _ := strings.Cut(strings.TrimSpace(l), " ")
		if rest == "*" {
			rest = twoInputs
		}
		var r cellRule
		pins, params, _ := strings.Cut(rest, "|")
		isOut := false
		//nolint:modernize // recorded proofs
		for _, f := range strings.Fields(pins) {
			if f == ">" {
				isOut = true
				continue
			}
			name, width, _ := strings.Cut(f, "=")
			r.pins = append(r.pins, pinRule{name, width, isOut})
		}
		//nolint:modernize // recorded proofs
		for _, f := range strings.Fields(params) {
			name, form, _ := strings.Cut(f, "=")
			r.params = append(r.params, paramRule{name, form})
		}
		out[typ] = r
	}
	return out
}()

// allowedAttrs are the attributes that may be there. init and top have
// rules of their own. The others say where something came from, or tell a
// pass that no script has what to do: fsm_encoding is for `fsm`, full_case
// was for `proc`, which has run.
var allowedAttrs = []string{`\init`, `\top`, `\src`, `\paths`,
	`\fsm_encoding`, `\full_case`, `\module_not_derived`,
	`\single_bit_vector`, `\cells_not_processed`}

// A memRule is a memory of a design. Its name is that of the cell or of its
// MEMID in the hierarchy.
type memRule struct {
	at                       *regexp.Regexp
	size, width, addr, reads int
	writes                   int
	// open: the reads need no clock.
	open bool
	// full: every bit has a start of 0 or 1, else none has.
	full bool
	// count is how often the design has it.
	count int
}

// A sideRule is what the list allows one side of a proof.
type sideRule struct {
	top   string
	ports []proofPort
	mems  []memRule
	// mapped: cells of the iCE40, else those of Yosys.
	mapped bool
	// x reports whether a pin or port may have an x.
	x func(typ, pin string) bool
	// open: an instance may leave an output open.
	open bool
	// init: the proof looks at what a register starts with. Those of
	// macc and bram compare a step from any state.
	init bool
}

// A sideCheck is one run of the list.
type sideCheck struct {
	sideRule
	n    *export.Netlist
	mods map[string]*modCheck
	mems []int // how often the design has each of the rules
}

// A modCheck has the drivers of the bits of a module.
type modCheck struct {
	m *export.Module
	// by is the driver of each bit of each wire.
	by [][]driver
	// clocks are the inputs that clock something in it.
	clocks map[rtl.NetID]bool
	cells  map[string]bool
	uses   int
	done   bool
}

// A driver is an input (cell -1), the pin of a cell, or another bit.
type driver struct {
	kind driverKind
	cell int
	pin  int
	bit  int
	from rtl.SigBit
}

type driverKind uint8

const (
	noDriver driverKind = iota
	byInput
	byCell
	byName
)

// allowed checks a design with the list.
func (r sideRule) allowed(n *export.Netlist) error {
	c := &sideCheck{sideRule: r, n: n, mods: map[string]*modCheck{},
		mems: make([]int, len(r.mems))}
	for _, m := range n.Modules {
		if c.mods[m.ID] != nil {
			return fmt.Errorf("two modules %s", m.ID)
		}
		c.mods[m.ID] = &modCheck{m: m, cells: map[string]bool{},
			clocks: map[rtl.NetID]bool{}}
	}
	top := c.mods[`\`+r.top]
	if top == nil {
		return fmt.Errorf("no module %s", r.top)
	}
	if err := c.topPorts(top.m); err != nil {
		return err
	}
	for _, m := range n.Modules {
		if err := c.module(m); err != nil {
			return fmt.Errorf("%s: %w", m.ID, err)
		}
	}
	if top.uses > 0 {
		return fmt.Errorf("%s has an instance", r.top)
	}
	for _, m := range n.Modules {
		if x := c.mods[m.ID]; x != top && x.uses == 0 {
			return fmt.Errorf("%s has no instance", m.ID)
		}
	}
	if err := c.clocked(top, nil); err != nil {
		return err
	}
	for _, id := range slices.Sorted(maps.Keys(top.clocks)) {
		if top.m.Wires[id].ID != `\clk` {
			return fmt.Errorf("%s is a clock", top.m.Wires[id].ID)
		}
	}
	c.count(top)
	for i, k := range c.mems {
		if k != r.mems[i].count {
			return fmt.Errorf("%d memories are %s, not %d", k,
				r.mems[i].at, r.mems[i].count)
		}
	}
	return nil
}

// count adds the memories of x and below it.
func (c *sideCheck) count(x *modCheck) {
	for i := range x.m.Cells {
		if k := &x.m.Cells[i]; k.Type == "$mem_v2" {
			c.mems[c.rule(k)]++
		} else if sub := c.mods[k.Type]; sub != nil && !c.mapped {
			c.count(sub)
		}
	}
}

// rule returns the memRule of a memory, or -1.
func (c *sideCheck) rule(k *export.Cell) int {
	id, _ := k.Param("MEMID")
	name := strings.TrimPrefix(id.Text, `\`)
	return slices.IndexFunc(c.sideRule.mems, func(r memRule) bool {
		return r.at.MatchString(name)
	})
}

func (c *sideCheck) topPorts(m *export.Module) error {
	left := map[string]proofPort{}
	for _, p := range c.ports {
		left[`\`+p.name] = p
	}
	for _, w := range m.Wires[1:] {
		if w.Port == 0 {
			continue
		}
		p, ok := left[w.ID]
		delete(left, w.ID)
		if dir := map[bool]rtl.Dir{true: rtl.Out}[p.out]; !ok ||
			p.width != w.Width || dir != w.Dir {
			return fmt.Errorf("port %s is an %v of %d bits", w.ID, w.Dir,
				w.Width)
		}
	}
	for _, p := range c.ports {
		if _, ok := left[`\`+p.name]; ok {
			return fmt.Errorf("no port %s", p.name)
		}
	}
	return nil
}

func (c *sideCheck) attrs(what string, as []export.Prop) error {
	for i, a := range as {
		if !slices.Contains(allowedAttrs, a.ID) &&
			!strings.HasPrefix(a.ID, `\gohard.`) {
			return fmt.Errorf("%s has the attribute %s", what, a.ID)
		}
		if slices.ContainsFunc(as[:i], func(b export.Prop) bool {
			return a.ID == b.ID
		}) {
			return fmt.Errorf("%s has two attributes %s", what, a.ID)
		}
	}
	return nil
}

func isOne(v export.Value) bool {
	n, ok := v.Bits.Uint64()
	return !v.IsText && ok && n == 1
}

func (c *sideCheck) module(m *export.Module) error {
	rule, model := allowedCells[strings.TrimPrefix(m.ID, `\`)]
	if model = model && c.mapped; model {
		return c.model(m, rule)
	}
	isTop := m.ID == `\`+c.top
	if c.mapped && !isTop {
		return errors.New("a cell that is not on the list")
	}
	if err := c.attrs("the module", slices.DeleteFunc(
		slices.Clone(m.Attrs), func(p export.Prop) bool {
			return p.ID == `\top`
		})); err != nil {
		return err
	}
	for _, a := range m.Attrs {
		if a.ID == `\init` || a.ID == `\top` &&
			(!isTop || !isOne(a.Value)) {
			return fmt.Errorf("the module has the attribute %s", a.ID)
		}
	}
	if len(m.Params) > 0 {
		return fmt.Errorf("a parameter %s", m.Params[0])
	}
	x := c.mods[m.ID]
	names := map[string]bool{}
	x.by = make([][]driver, len(m.Wires))
	for i, w := range m.Wires {
		if i == 0 {
			continue
		}
		if names[w.ID] {
			return fmt.Errorf("two wires %s", w.ID)
		}
		names[w.ID] = true
		x.by[i] = make([]driver, w.Width)
		if w.Port > 0 && w.Dir == rtl.InOut {
			return fmt.Errorf("port %s is an inout", w.ID)
		}
		if w.Port > 0 && w.Dir == rtl.In {
			for k := range x.by[i] {
				x.by[i][k].kind = byInput
			}
		}
		if err := c.attrs(w.ID, w.Attrs); err != nil {
			return err
		}
	}
	for i := range m.Cells {
		if err := c.cell(x, i); err != nil {
			return fmt.Errorf("%s: %w", m.Cells[i].ID, err)
		}
	}
	for _, k := range m.Conns {
		if k.L.Width() != k.R.Width() {
			return errors.New("a connection of two widths")
		}
		r := k.R.Bits()
		for i, l := range k.L.Bits() {
			if err := x.drive(l, driver{kind: byName,
				from: r[i]}); err != nil {
				return err
			}
			to := x.m.Wires[l.Net].ID
			if err := c.constant("", to, r[i]); err != nil {
				return err
			}
		}
	}
	return c.read(x)
}

// model checks the empty module of a cell of the iCE40 (R8).
func (c *sideCheck) model(m *export.Module, rule cellRule) error {
	kind := ""
	for _, a := range m.Attrs {
		switch {
		case a.ID == `\blackbox` && isOne(a.Value):
			kind = a.ID
		case !strings.HasPrefix(a.ID, `\gohard.`):
			return fmt.Errorf("the model has the attribute %s", a.ID)
		}
	}
	if kind == "" {
		return errors.New("the model is no black box")
	}
	if len(m.Cells)+len(m.Conns)+len(m.Params) > 0 {
		return errors.New("the model is not empty")
	}
	left := map[string]pinRule{}
	for _, p := range rule.pins {
		left[p.name] = p
	}
	for _, o := range moreOutputs[strings.TrimPrefix(m.ID, `\`)] {
		left[o] = pinRule{o, "1", true}
	}
	for _, w := range m.Wires[1:] {
		id := strings.TrimPrefix(w.ID, `\`)
		p, ok := left[id]
		delete(left, id)
		if !ok || w.Port == 0 || strconv.Itoa(w.Width) != p.width ||
			w.Dir != map[bool]rtl.Dir{true: rtl.Out}[p.out] {
			return fmt.Errorf("the model has %s as an %v of %d bits", id,
				w.Dir, w.Width)
		}
		for _, a := range w.Attrs {
			if !strings.HasPrefix(a.ID, `\gohard.`) {
				return fmt.Errorf("%s has the attribute %s", id, a.ID)
			}
		}
	}
	for _, p := range sortedKeys(left) {
		return fmt.Errorf("the model has no %s", p)
	}
	return nil
}

func (x *modCheck) drive(b rtl.SigBit, d driver) error {
	if b.Net == 0 {
		return errors.New("a constant has a driver")
	}
	//nolint:revive // recorded proofs
	if by := &x.by[b.Net][b.Bit]; by.kind != noDriver {
		return fmt.Errorf("%s has two drivers", x.name(b))
	} else {
		*by = d
	}
	return nil
}

func (x *modCheck) name(b rtl.SigBit) string {
	return fmt.Sprintf("bit %d of %s", b.Bit, x.m.Wires[b.Net].ID)
}

// constant checks R4 for a bit that something reads.
func (c *sideCheck) constant(typ, pin string, b rtl.SigBit) error {
	if b.Net != 0 || b.Const.Defined() ||
		b.Const == rtl.X && c.x != nil && c.x(typ, pin) {
		return nil
	}
	return fmt.Errorf("%s has the constant %v", pin, b.Const)
}

// root follows names to what drives a bit. An undriven one gives kind
// noDriver, a constant byName.
func (x *modCheck) root(b rtl.SigBit) (rtl.SigBit, driver, error) {
	// No chain is longer than the bits there are.
	for range 1 << 20 {
		if b.Net == 0 {
			return b, driver{kind: byName, from: b}, nil
		}
		d := x.by[b.Net][b.Bit]
		if d.kind != byName {
			return b, d, nil
		}
		b = d.from
	}
	return b, driver{}, fmt.Errorf("%s drives itself", x.name(b))
}

// width returns what w of a rule is for a cell.
func (r cellRule) width(w string, params map[string]export.Value) int {
	num := func(p string) int {
		if n, err := strconv.Atoi(p); err == nil {
			return n
		}
		n, ok := params[p].Bits.Uint64()
		if !ok || n > rtl.MaxWidth {
			return -1
		}
		return int(n)
	}
	if a, b, ok := strings.Cut(w, "*"); ok {
		return num(a) * num(b)
	}
	if a, b, ok := strings.Cut(w, "^"); ok {
		return num(a) << max(min(num(b), 30), 0)
	}
	return num(w)
}

func (c *sideCheck) cell(x *modCheck, i int) error {
	k := &x.m.Cells[i]
	if err := c.attrs("it", k.Attrs); err != nil {
		return err
	}
	for _, a := range k.Attrs {
		if a.ID == `\init` || a.ID == `\top` {
			return fmt.Errorf("it has the attribute %s", a.ID)
		}
	}
	if x.cells[k.ID] {
		return errors.New("two cells have this name")
	}
	x.cells[k.ID] = true
	// techmap takes a cell of the module \$add for one of its own, and the
	// checks here would not.
	if strings.HasPrefix(k.Type, `\$`) {
		return fmt.Errorf("the type %s is not on the list", k.Type)
	}
	typ := strings.TrimPrefix(k.Type, `\`)
	rule, ok := allowedCells[typ]
	if ok = ok && strings.HasPrefix(typ, "SB_") == c.mapped; !ok {
		sub := c.mods[k.Type]
		if sub == nil || c.mapped {
			return fmt.Errorf("the type %s is not on the list", typ)
		}
		sub.uses++
		rule = cellRule{}
		for _, w := range sub.m.Wires[1:] {
			if w.Port > 0 {
				rule.pins = append(rule.pins, pinRule{
					strings.TrimPrefix(w.ID, `\`), strconv.Itoa(w.Width),
					w.Dir == rtl.Out,
				})
			}
		}
	} else if c.mapped {
		if c.mods[k.Type] == nil {
			return fmt.Errorf("no model %s", typ)
		}
		c.mods[k.Type].uses++
	}
	params := map[string]export.Value{}
	for _, p := range k.Params {
		id := strings.TrimPrefix(p.ID, `\`)
		if _, twice := params[id]; twice {
			return fmt.Errorf("two parameters %s", id)
		}
		params[id] = p.Value
	}
	for _, p := range rule.params {
		v, ok := params[p.name]
		if !ok {
			return fmt.Errorf("no parameter %s", p.name)
		}
		if !c.form(rule, p.form, v, params) {
			return fmt.Errorf("the parameter %s is %.99s", p.name,
				string(v.Bits)+v.Text)
		}
	}
	if len(params) != len(rule.params) {
		return fmt.Errorf("the parameters are %q", sortedKeys(params))
	}
	left := map[string]pinRule{}
	for _, p := range rule.pins {
		left[p.name] = p
	}
	for n, p := range k.Ports {
		id := strings.TrimPrefix(p.ID, `\`)
		r, ok := left[id]
		delete(left, id)
		if !ok {
			return fmt.Errorf("the pin %s is not on the list", id)
		}
		if w := rule.width(r.width, params); p.Sig.Width() != w &&
			(!c.open || !r.out || len(p.Sig) > 0 || typ[0] == '$') {
			return fmt.Errorf("%s has %d bits, not %d", id, p.Sig.Width(),
				w)
		}
		if p.HasDir && p.Dir != map[bool]rtl.Dir{true: rtl.Out}[r.out] {
			return fmt.Errorf("%s is an %v", id, p.Dir)
		}
		for at, b := range p.Sig.Bits() {
			if !r.out {
				if err := c.constant(typ, id, b); err != nil {
					return err
				}
				continue
			}
			if err := x.drive(b, driver{kind: byCell, cell: i, pin: n,
				bit: at}); err != nil {
				return err
			}
		}
	}
	for _, p := range sortedKeys(left) {
		if !c.open || !left[p].out || strings.HasPrefix(typ, "$") {
			return fmt.Errorf("no pin %s", p)
		}
	}
	if typ == "$mem_v2" {
		return c.memory(k, params)
	}
	return nil
}

// form checks a parameter, see cellRules.
func (c *sideCheck) form(r cellRule, form string, v export.Value,
	params map[string]export.Value,
) bool {
	if form == "s" {
		return v.IsText
	}
	if v.IsText || v.Bits == "" {
		return false
	}
	only := func(set string) bool {
		return strings.Trim(string(v.Bits), set) == ""
	}
	n, num := v.Bits.Uint64()
	switch form[0] {
	case 'n':
		return num && n > 0 && n <= rtl.MaxWidth
	case 'b':
		return num && n <= 1
	case 'M': // the modes of a block RAM that systemMemories has
		return num && (n == 0 || n == 1 || n == 3)
	case 'm':
		return only("01")
	case 'z':
		return only("0")
	case 'X':
		return only("x") || only("0")
	case 'I':
		return only("01x")
	case 'v':
		return only("01") && len(v.Bits) == r.width(form[1:], params)
	case '=':
		return num && strconv.FormatUint(n, 10) == form[1:]
	case '#':
		return string(v.Bits) == form[1:]
	}
	return false
}

// memory checks R6.
func (c *sideCheck) memory(k *export.Cell,
	params map[string]export.Value,
) error {
	num := func(p string) int {
		n, _ := params[p].Bits.Uint64()
		return int(n)
	}
	name := strings.TrimPrefix(params["MEMID"].Text, `\`)
	i := c.rule(k)
	if i < 0 {
		return fmt.Errorf("the memory %s is not on the list", name)
	}
	r := c.sideRule.mems[i]
	for _, p := range []struct {
		name string
		want int
	}{{"SIZE", r.size}, {"WIDTH", r.width}, {"ABITS", r.addr},
		{"RD_PORTS", r.reads}, {"WR_PORTS", r.writes}} {
		if n := num(p.name); n != p.want {
			return fmt.Errorf("%s of %s is %d, not %d", p.name, name, n,
				p.want)
		}
	}
	for _, p := range []struct {
		name string
		n    int
	}{{"RD_CLK_ENABLE", r.reads}, {"RD_CLK_POLARITY", r.reads},
		{"WR_CLK_ENABLE", r.writes}, {"WR_CLK_POLARITY", r.writes}} {
		want := strings.Repeat("1", max(p.n, 1))
		if r.open && p.name[0] == 'R' || p.n == 0 {
			want = strings.Repeat("0", max(p.n, 1))
		}
		if r.open && p.name == "RD_CLK_POLARITY" {
			continue // of no clock
		}
		if s := string(params[p.name].Bits); s != want {
			return fmt.Errorf("%s of %s is %s, not %s", p.name, name, s,
				want)
		}
	}
	init := string(params["INIT"].Bits)
	if r.full && (len(init) != r.size*r.width ||
		strings.Trim(init, "01") != "") ||
		!r.full && strings.Trim(init, "x") != "" {
		return fmt.Errorf("INIT of %s is %.99s", name, init)
	}
	for _, p := range []string{"RD_ARST", "RD_SRST"} {
		for _, b := range k.Port(p).Bits() {
			if b.Net != 0 || b.Const != rtl.Zero {
				return fmt.Errorf("%s of %s is in use", p, name)
			}
		}
	}
	return nil
}

// read checks R3 for what the module reads, R7 for its registers and R9.
func (c *sideCheck) read(x *modCheck) error {
	driven := func(b rtl.SigBit) error {
		end, d, err := x.root(b)
		if err == nil && d.kind == noDriver {
			err = fmt.Errorf("%s has no driver", x.name(end))
		}
		return err
	}
	for i, w := range x.m.Wires[1:] {
		id := rtl.NetID(i + 1)
		for k := range w.Width {
			b := rtl.SigBit{Net: id, Bit: k}
			if w.Port > 0 && w.Dir == rtl.Out {
				if err := driven(b); err != nil {
					return err
				}
			} else if _, _, err := x.root(b); err != nil {
				return err
			}
		}
		if err := c.start(x, id, w); err != nil {
			return err
		}
	}
	for i := range x.m.Cells {
		k := &x.m.Cells[i]
		for _, p := range k.Ports {
			for _, b := range p.Sig.Bits() {
				if b.Net == 0 {
					continue
				}
				if err := driven(b); err != nil {
					return fmt.Errorf("%s of %s: %w", p.ID, k.ID, err)
				}
			}
		}
		if k.Type == "$pmux" {
			if err := x.exclusive(k.Port("S")); err != nil {
				//nolint:staticcheck // recorded proofs
				return fmt.Errorf("S of %s: %w", k.ID, err)
			}
		}
		if k.Type == "$shiftx" {
			if err := x.inside(k); err != nil {
				//nolint:staticcheck // recorded proofs
				return fmt.Errorf("B of %s: %w", k.ID, err)
			}
		}
	}
	return nil
}

// start checks the init of a wire: each bit that is not x is a bit of a
// register.
func (c *sideCheck) start(x *modCheck, id rtl.NetID, w export.Wire) error {
	for _, a := range w.Attrs {
		if a.ID == `\top` {
			return fmt.Errorf("%s has the attribute %s", w.ID, a.ID)
		}
		if a.ID != `\init` {
			continue
		}
		v := string(a.Value.Bits)
		if a.Value.IsText || len(v) != w.Width ||
			strings.Trim(v, "01x") != "" || !c.init {
			return fmt.Errorf("init of %s is %.99s", w.ID, v)
		}
		for k := range w.Width {
			if v[len(v)-1-k] == 'x' {
				continue
			}
			_, d, err := x.root(rtl.SigBit{Net: id, Bit: k})
			if err != nil {
				return err
			}
			// A module may have an output Q as well.
			if d.kind != byCell || x.m.Cells[d.cell].Type[0] != '$' ||
				x.m.Cells[d.cell].Ports[d.pin].ID != `\Q` {
				return fmt.Errorf("bit %d of %s has an init and is no "+
					"register", k, w.ID)
			}
		}
	}
	return nil
}

// isClock reports whether a pin clocks a cell of the list. The clock of a
// port of a memory that is off does not (memRule has which are).
func isClock(k *export.Cell, pin string) bool {
	switch pin {
	case `\CLK`:
		return true
	case `\C`:
		return strings.HasPrefix(k.Type, `\SB_DFF`)
	case `\RCLK`:
		return true
	case `\WCLK`: // a ROM has no writes, and may have no clock for them
		return !k.Port("WCLK").Same(rtl.C("0")) ||
			!k.Port("WE").Same(rtl.C("0"))
	case `\RD_CLK`, `\WR_CLK`:
		on, _ := k.Param(pin[1:] + "_ENABLE")
		return strings.Contains(string(on.Bits), "1")
	}
	return false
}

// clocked finds the inputs that clock a module and what is below it.
func (c *sideCheck) clocked(x *modCheck, above []*modCheck) error {
	if slices.Contains(above, x) {
		return fmt.Errorf("%s is inside itself", x.m.ID)
	}
	if x.done {
		return nil
	}
	x.done = true
	clock := func(k *export.Cell, p export.PortConn) error {
		for _, b := range p.Sig.Bits() {
			end, d, err := x.root(b)
			if err != nil {
				return err
			}
			if d.kind != byInput {
				return fmt.Errorf("%s: the clock %s of %s is no input",
					x.m.ID, p.ID, k.ID)
			}
			x.clocks[end.Net] = true
		}
		return nil
	}
	for i := range x.m.Cells {
		k := &x.m.Cells[i]
		sub := c.mods[k.Type]
		if sub != nil && !c.mapped {
			if err := c.clocked(sub, append(above, x)); err != nil {
				return err
			}
		}
		for _, p := range k.Ports {
			use := isClock(k, p.ID)
			if sub != nil && !c.mapped {
				use = false
				for _, id := range slices.Sorted(maps.Keys(sub.clocks)) {
					use = use || sub.m.Wires[id].ID == p.ID
				}
			}
			if use {
				if err := clock(k, p); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// A choice is what a select needs: signal is one of the values, whose
// highest bit is first.
type choice struct {
	signal string
	values []string
}

// exclusive checks R9: each select says that the same signal has some
// value, and no value is in two.
func (x *modCheck) exclusive(s rtl.Sig) error {
	seen := map[string]int{}
	signal := ""
	for i, b := range s.Bits() {
		c, err := x.choice(b, 0)
		if err != nil {
			return fmt.Errorf("bit %d: %w", i, err)
		}
		if signal == "" {
			signal = c.signal
		}
		if c.signal != signal {
			return fmt.Errorf("bit %d is not about the signal of bit 0", i)
		}
		for _, v := range c.values {
			if k, ok := seen[v]; ok && k != i {
				return fmt.Errorf("bits %d and %d hold for %s", k, i, v)
			}
			seen[v] = i
		}
	}
	return nil
}

func (x *modCheck) roots(s rtl.Sig) (string, bool, error) {
	var b strings.Builder
	constant := true
	for _, y := range slices.Backward(s.Bits()) {
		end, _, err := x.root(y)
		if err != nil {
			return "", false, err
		}
		if end.Net == 0 {
			b.WriteString(end.Const.String())
			continue
		}
		constant = false
		fmt.Fprintf(&b, "<%d.%d>", end.Net, end.Bit)
	}
	return b.String(), constant, nil
}

func (x *modCheck) choice(b rtl.SigBit, depth int) (choice, error) {
	none := errors.New("it is no comparison with a constant")
	end, d, err := x.root(b)
	if err != nil || d.kind != byCell || depth > 64 {
		return choice{}, errors.Join(none, err)
	}
	k := &x.m.Cells[d.cell]
	if d.bit > 0 {
		return choice{}, none
	}
	_ = end
	a, _, err := x.roots(k.Port("A"))
	if err != nil {
		return choice{}, err
	}
	switch k.Type {
	case "$logic_not":
		return choice{a, []string{strings.Repeat("0",
			k.Port("A").Width())}}, nil
	case "$eq":
		v, constant, err := x.roots(k.Port("B"))
		if err != nil {
			return choice{}, err
		}
		w := k.Port("A").Width()
		if w != len(v) && isSigned(k) {
			return choice{}, none
		}
		if !constant || strings.Trim(v, "01") != "" ||
			w < len(v) && strings.Trim(v[:len(v)-w], "0") != "" {
			return choice{}, none
		}
		if len(v) < w {
			v = strings.Repeat("0", w-len(v)) + v
		}
		return choice{a, []string{v[len(v)-w:]}}, nil
	case "$or", "$reduce_or", "$reduce_bool":
		parts := k.Port("A").Bits()
		if k.Type == "$or" {
			if len(parts) != 1 || k.Port("B").Width() != 1 {
				return choice{}, none
			}
			parts = append(parts, k.Port("B").Bits()...)
		}
		var out choice
		for _, p := range parts {
			c, err := x.choice(p, depth+1)
			if err != nil {
				return choice{}, err
			}
			if out.signal == "" {
				out.signal = c.signal
			}
			if c.signal != out.signal {
				return choice{}, errors.New("it is about two signals")
			}
			out.values = append(out.values, c.values...)
		}
		return out, nil
	}
	return choice{}, none
}

// isSigned reports whether a cell extends its inputs by their sign.
func isSigned(k *export.Cell) bool {
	a, _ := k.Param("A_SIGNED")
	b, _ := k.Param("B_SIGNED")
	return isOne(a) && isOne(b)
}

// inside checks R9 for a $shiftx: all bits that it can take are in A.
func (x *modCheck) inside(k *export.Cell) error {
	b := k.Port("B")
	most, err := x.most(b, 0)
	if err != nil {
		return err
	}
	last := k.Port("A").Width() - k.Port("Y").Width()
	if last < 0 || most > uint64(last) {
		return fmt.Errorf("it may be %d, and %d is the last", most, last)
	}
	// Of a signed B, the highest bit means less than 0.
	if v, _ := k.Param("B_SIGNED"); isOne(v) &&
		(b.Width() < 64 && most>>(b.Width()-1) != 0) {
		return errors.New("it may be less than 0")
	}
	return nil
}

// tooMuch is what most returns for all that is not less.
const tooMuch = 1 << 31

// most returns a number that s, without a sign, is never above. It looks
// through sums and products, with which GHDL counts the bits of a choice.
func (x *modCheck) most(s rtl.Sig, depth int) (uint64, error) {
	bits := s.Bits()
	var by []driver
	top := 0 // the bits up to the last that is not always 0
	value, constant := uint64(0), true
	for i, b := range bits {
		end, d, err := x.root(b)
		if err != nil {
			return 0, err
		}
		by = append(by, d)
		if end.Net == 0 && end.Const == rtl.Zero {
			continue
		}
		top = i + 1
		constant = constant && end.Net == 0
		if i < 31 {
			value |= 1 << i
		}
	}
	if top > 31 && constant {
		return tooMuch, nil
	}
	if constant || depth > 64 {
		return min(value, tooMuch), nil
	}
	all := uint64(tooMuch)
	if top <= 31 {
		all = 1<<top - 1
	}
	// The whole output of one cell, from its lowest bit on.
	d := by[0]
	if d.kind != byCell {
		return all, nil
	}
	k := &x.m.Cells[d.cell]
	if k.Type != "$add" && k.Type != "$mul" || isSigned(k) ||
		k.Port("Y").Width() > top {
		return all, nil
	}
	for i := range top {
		if by[i].kind != byCell || by[i].cell != d.cell || by[i].bit != i {
			return all, nil
		}
	}
	a, err := x.most(k.Port("A"), depth+1)
	if err != nil {
		return 0, err
	}
	b, err := x.most(k.Port("B"), depth+1)
	if err != nil {
		return 0, err
	}
	// Neither is above 1<<31, so that this has no overflow. What does
	// not fit into Y may be anything there.
	n := a + b
	if k.Type == "$mul" {
		n = a * b
	}
	return min(n, all), nil
}

// readSide reads a file for the list (R10). exact demands that the text is
// as GoHard writes it.
func readSide(name string, text []byte, exact bool) (*export.Netlist,
	error) {
	if strings.HasSuffix(name, ".json") {
		if probs := export.CheckJSON(text); len(probs) > 0 {
			return nil, errors.New(probs[0])
		}
		if err := oneKey(text); err != nil {
			return nil, err
		}
		return export.ReadJSON(text)
	}
	n, err := export.ReadRTLIL(text)
	if err != nil || !exact {
		return n, err
	}
	if again := n.RTLIL(); !bytes.Equal(again, text) {
		return nil, errors.New("it is not what GoHard would write")
	}
	return n, nil
}

// oneKey refuses an object with a key twice, of which a reader has one.
func oneKey(text []byte) error {
	dec := json.NewDecoder(bytes.NewReader(text))
	var walk func() error
	walk = func() error {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if t == json.Delim('{') || t == json.Delim('[') {
			keys := map[string]bool{}
			for dec.More() {
				if t == json.Delim('{') {
					k, err := dec.Token()
					if err != nil {
						return err
					}
					s, _ := k.(string)
					if keys[s] {
						return fmt.Errorf("two keys %s", s)
					}
					keys[s] = true
				}
				if err := walk(); err != nil {
					return err
				}
			}
			_, err = dec.Token()
		}
		return err
	}
	if err := walk(); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("text after the netlist")
	}
	return nil
}

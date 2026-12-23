package main

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

// This file compares what a solver of rtl_unbounded.go is given with the
// designs it is about. The list of rtl_allow.go says that the scripts may
// not drop anything; this finds it if one does all the same: a port, a
// register, a memory or an output of the miter that is gone is an error.

// A proofRun is one run of a proof in a directory.
type proofRun struct {
	dir string
	tl  *toolset
	// refused: the list must refuse a side of this proof. It then goes
	// on without the list, as the scripts have to find the fault too.
	refused bool
	why     string // what the list said
	sides   map[string]*export.Netlist
	// edit changes a side before the list reads it, for rtl_mutants.go.
	edit func(name string, text []byte) ([]byte, error)
	// hunt looks for a fault in the miter of the system before the solver
	// does, for rtl_mutants.go. It can only refute.
	hunt func(dir string) (bool, error)
	// given says what the solver got, for the recording.
	given string
}

// side holds a file to the list.
func (p *proofRun) side(name, file string) error {
	text, err := os.ReadFile(filepath.Join(p.dir, file))
	if err != nil {
		return err
	}
	if p.edit != nil {
		if text, err = p.edit(name, text); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(p.dir, file), text,
			0o644); err != nil {
			return err
		}
	}
	n, err := readSide(file, text, file == "gohard.il")
	if err == nil {
		if p.sides == nil {
			p.sides = map[string]*export.Netlist{}
		}
		p.sides[name] = n
		err = sides[name].allowed(n)
	}
	if err != nil {
		err = &refusal{fmt.Errorf("%s: %w", file, err)}
		if p.refused {
			p.why = err.Error()
			return nil
		}
	}
	return err
}

// A refusal is what the list says.
type refusal struct{ error }

func (r *refusal) Unwrap() error { return r.error }

// registers counts the bits of the registers that a side has.
func (p *proofRun) registers(name string) int {
	n := p.sides[name]
	if n == nil {
		return 0
	}
	var count func(m *export.Module, depth int) int
	count = func(m *export.Module, depth int) int {
		out := 0
		for i := range m.Cells {
			c := &m.Cells[i]
			sub := n.Module(c.Type)
			switch {
			case strings.HasPrefix(c.Type, `\SB_DFF`),
				c.Type[0] == '$' && strings.Contains(c.Type, "dff"):
				out += c.Port("Q").Width()
			case sub != nil && depth < 100:
				out += count(sub, depth+1)
			}
		}
		return out
	}
	return count(n.Module(`\`+sides[name].top), 0)
}

func (p *proofRun) read(file string) ([]byte, error) {
	return os.ReadFile(filepath.Join(p.dir, file))
}

// module reads the only module with cells of a file that Yosys wrote.
func (p *proofRun) module(file string) (*yosysModule,
	map[string]yosysCell, error) {
	text, err := p.read(file)
	if err != nil {
		return nil, nil, err
	}
	var f struct {
		Modules map[string]yosysModule `json:"modules"`
	}
	if err := json.Unmarshal(text, &f); err != nil {
		return nil, nil, fmt.Errorf("%s: %w", file, err)
	}
	var top *yosysModule
	cells := map[string]yosysCell{}
	for _, n := range sortedKeys(f.Modules) {
		m := f.Modules[n]
		if len(m.Cells) == 0 {
			continue
		}
		if top != nil {
			return nil, nil, fmt.Errorf("%s has two modules", file)
		}
		top = &m
		for _, id := range sortedKeys(m.Cells) {
			var c yosysCell
			if err := json.Unmarshal(m.Cells[id], &c); err != nil {
				return nil, nil, fmt.Errorf("%s: %w", file, err)
			}
			cells[id] = c
		}
	}
	if top == nil {
		return nil, nil, fmt.Errorf("%s is empty", file)
	}
	return top, cells, nil
}

func yosysRegister(c yosysCell) bool {
	return strings.HasPrefix(c.Type, "$_") &&
		strings.Contains(c.Type, "DFF") ||
		strings.HasPrefix(c.Type, "$") && strings.Contains(c.Type, "dff")
}

// pairs checks the problem of maccEquiv: each register of either side is
// in a pair, no pair is lost, and each bit of an output is one.
func (p *proofRun) pairs(a, b string, ports []proofPort) error {
	m, cells, err := p.module("pairs.json")
	if err != nil {
		return err
	}
	if err := checkPorts(ports, m.Ports); err != nil {
		return err
	}
	arms, pairs := map[any]bool{}, map[any]bool{}
	for _, c := range cells {
		if c.Type == "$equiv" {
			for _, pin := range []string{"A", "B"} {
				arms[c.Connections[pin][0]] = true
			}
			pairs[c.Connections["Y"][0]] = true
		}
	}
	regs := 0
	for _, id := range sortedKeys(cells) {
		c := cells[id]
		if !yosysRegister(c) {
			continue
		}
		for _, q := range c.Connections["Q"] {
			regs++
			if !arms[q] {
				return fmt.Errorf("the register %s is in no pair", id)
			}
		}
	}
	na, nb := p.registers(a), p.registers(b)
	if regs != na+nb || len(pairs) != na || na != nb {
		return fmt.Errorf("%d registers in %d pairs, but the designs "+
			"have %d and %d", regs, len(pairs), na, nb)
	}
	for _, o := range ports {
		for i, bit := range m.Ports[o.name].Bits {
			if o.out && !pairs[bit] {
				return fmt.Errorf("bit %d of %s is not compared", i,
					o.name)
			}
		}
	}
	p.given = fmt.Sprintf("%d pairs of registers, all outputs", len(pairs))
	return nil
}

// An aiger is the first line of an AIGER file.
type aiger struct {
	in, latches, out, bad int
}

func (p *proofRun) aiger(file string) (aiger, error) {
	var a aiger
	f, err := os.Open(filepath.Join(p.dir, file))
	if err != nil {
		return a, err
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return a, err
	}
	var vars, ands int
	n, _ := fmt.Sscanf(line, "aig %d %d %d %d %d %d", &vars, &a.in,
		&a.latches, &a.out, &ands, &a.bad)
	if n < 5 {
		return a, fmt.Errorf("%s begins with %q", file, line)
	}
	return a, nil
}

// miter checks how many inputs and outputs the problem of a miter has.
func (p *proofRun) miter(in, out, bad int) error {
	a, err := p.aiger("miter.aig")
	if err != nil {
		return err
	}
	if a.in != in || a.out != out || a.bad != bad {
		return fmt.Errorf("the miter has %d inputs and %d outputs, "+
			"not %d and %d", a.in, a.out+a.bad, in, out+bad)
	}
	p.given = strings.TrimPrefix(fmt.Sprintf("%s, %d inputs, "+
		"%d registers and %d outputs in the miter", p.given, a.in,
		a.latches, a.out+a.bad), ", ")
	return nil
}

func widths(ports []proofPort, out bool) int {
	n := 0
	for _, p := range ports {
		if p.out == out {
			n += p.width
		}
	}
	return n
}

// systemGiven checks a side of the miter of the system: it has the ports
// that the top connects and no other, all its registers but those that
// opt has merged (less) and no bit of an output that is open, or constant
// where the design does not say so.
func (p *proofRun) systemGiven(t *topModule, s int, file, side string,
	less bool, constant map[string]string,
) error {
	m, cells, err := p.module(file)
	if err != nil {
		return err
	}
	if err := checkPorts(t.sides[s], m.Ports); err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	regs, driven := 0, map[any]bool{}
	for _, id := range sortedKeys(cells) {
		c := cells[id]
		if yosysRegister(c) {
			regs += len(c.Connections["Q"])
		}
		for _, pin := range []string{"Y", "Q", "O"} {
			for _, b := range c.Connections[pin] {
				driven[b] = true
			}
		}
		if strings.Contains(c.Type, "mem") {
			return fmt.Errorf("%s has the memory %s", file, c.Type)
		}
	}
	for _, x := range t.sides[s] {
		for _, b := range m.Ports[x.name].Bits {
			driven[b] = driven[b] || !x.out
		}
	}
	want := p.registers(side)
	if regs > want || !less && regs != want {
		return fmt.Errorf("%s has %d registers, the design %d", file, regs,
			want)
	}
	for _, x := range t.sides[s] {
		if !x.out {
			continue
		}
		// As a constant: the highest bit first.
		var b strings.Builder
		for _, y := range slices.Backward(m.Ports[x.name].Bits) {
			if c, ok := y.(string); ok {
				b.WriteString(c)
			} else if b.WriteByte('.'); !driven[y] {
				return fmt.Errorf("%s: %s is open", file, x.name)
			}
		}
		want, ok := constant[x.name]
		if !ok {
			want = strings.Repeat(".", x.width)
		}
		if b.String() != want {
			return fmt.Errorf("%s: %s is %s, not %s", file, x.name,
				b.String(), want)
		}
	}
	p.given = strings.TrimPrefix(fmt.Sprintf("%s, %d of %d registers",
		p.given, regs, want), ", ")
	return nil
}

// constants are the constant bits of the ports of a netlist, for
// systemGiven.
func constants(text []byte) (map[string]string, error) {
	n, err := export.ReadJSON(text)
	if err != nil {
		return nil, err
	}
	m := n.Module(`\soc`)
	if m == nil {
		return nil, errors.New("no module soc")
	}
	x := &modCheck{m: m, by: make([][]driver, len(m.Wires))}
	for i, w := range m.Wires {
		x.by[i] = make([]driver, w.Width)
	}
	for _, k := range m.Conns {
		r := k.R.Bits()
		for i, l := range k.L.Bits() {
			if err := x.drive(l, driver{kind: byName,
				from: r[i]}); err != nil {
				return nil, err
			}
		}
	}
	out := map[string]string{}
	for i, w := range m.Wires {
		if w.Port == 0 || w.Dir != rtl.Out {
			continue
		}
		var b strings.Builder
		for k := w.Width - 1; k >= 0; k-- {
			end, _, err := x.root(rtl.SigBit{Net: rtl.NetID(i), Bit: k})
			if err != nil {
				return nil, err
			}
			if end.Net == 0 {
				b.WriteString(end.Const.String())
			} else {
				b.WriteByte('.')
			}
		}
		out[w.ID[1:]] = b.String()
	}
	return out, nil
}

// smt checks a side that write_smt2 wrote by what its comments list: the
// ports, the registers and the memories, each with its size.
func smt(name string, text []byte, ports []proofPort, more ...string) error {
	want := map[string]bool{}
	for _, p := range ports {
		kind := "input"
		if p.out {
			kind = "output"
		}
		want[fmt.Sprintf("%s %s %d", kind, p.name, p.width)] = true
	}
	for _, m := range more {
		want[m] = true
	}
	for l := range strings.Lines(string(text)) {
		l, ok := strings.CutPrefix(strings.TrimSpace(l), "; yosys-smt2-")
		kind, _, _ := strings.Cut(l, " ")
		if !ok || !slices.Contains([]string{"input", "output", "register",
			"memory", "assert", "assume"}, kind) {
			continue
		}
		if !want[l] {
			return fmt.Errorf("%s has the %s", name, l)
		}
		delete(want, l)
	}
	for _, w := range sortedKeys(want) {
		return fmt.Errorf("%s has no %s", name, w)
	}
	return nil
}

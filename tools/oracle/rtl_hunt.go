package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// huntRounds and huntCycles are how long huntFault runs: in each round 64
// systems side by side, from power-up on.
const (
	huntRounds = 200
	huntCycles = 600
)

// huntFault looks for a clock cycle in which an output of miter.aig, the
// problem that the solver gets, is 1. A fault behind the bus of the system
// needs a program that gets there, which abc hardly finds. The memories
// are inputs of the miter, so that a program is just random words that are
// mostly instructions, and numbers that are mostly addresses. It can only
// refute.
func huntFault(dir string) (bool, error) {
	text, err := os.ReadFile(filepath.Join(dir, "miter.aig"))
	if err != nil {
		return false, err
	}
	g, err := readAIG(text)
	if err != nil {
		return false, err
	}
	if g.in < huntInputs {
		return false, fmt.Errorf("the miter has %d inputs", g.in)
	}
	r := &random{seed: 107}
	in := make([]uint64, g.in)
	for round := range huntRounds {
		g.reset()
		for t := range huntCycles {
			// A device needs time for what it was told to do.
			r.quiet = round%2 == 1 && t > huntCycles/4
			r.system(in, t)
			if g.step(in) {
				return true, nil
			}
		}
	}
	return false, nil
}

// The first inputs of the miter of the system, as write_aiger sorts them:
// clk, gpio_in, rstn, uart_rx, the word of the program and the two of the
// registers.
const (
	huntReset   = 5
	huntProgram = 7
	huntWords   = 3
	huntInputs  = huntProgram + huntWords*32
)

// system sets the inputs of 64 systems for a clock cycle.
func (r *random) system(in []uint64, cycle int) {
	for i := range in {
		in[i] = r.next()
	}
	in[huntReset] = ^uint64(0)
	if cycle < 8 {
		in[huntReset] = 0
	} else if !r.quiet && cycle > huntCycles/2 && r.pick(64) == 0 {
		in[huntReset] = r.next()
	}
	for w := range huntWords {
		bits := in[huntProgram+32*w:][:32]
		clear(bits)
		for k := range 64 {
			var v uint32
			if w == 0 {
				v = r.instruction()
			} else {
				v = r.number()
			}
			for b := range bits {
				bits[b] |= uint64(v>>b&1) << k
			}
		}
	}
}

// instruction returns a word that is mostly an instruction of RISC-V, and
// often one that writes or reads the bus.
func (r *random) instruction() uint32 {
	v := uint32(r.next())
	n := r.pick(100)
	if r.quiet && n < 35 && r.pick(16) > 0 {
		n = 40 // reads
	}
	if n < 60 { // small offsets
		v &= 0x0f_ff_ff_ff &^ (3 << 7) &^ (3 << 20)
	}
	op := func(code, funct3 uint32) uint32 {
		return v&^0x707f | funct3<<12 | code
	}
	some := uint32(r.pick(8))
	switch {
	case n < 35:
		return (op(0x23, some%3) &^ 0xfe000000) // stores
	case n < 55:
		return op(0x03, []uint32{0, 1, 2, 4, 5, 2, 2, 2}[some])
	case n < 70:
		return op(0x13, some)
	case n < 80:
		return op(0x33, some) &^ 0xbe000000
	case n < 83:
		return op(0x37, some)
	case n < 85:
		return op(0x17, some)
	case n < 89:
		return op(0x63, some)
	case n < 91:
		return op(0x6f, some)
	case n < 96:
		return op(0x73, some)
	}
	return uint32(r.next())
}

// number returns the contents of a register, mostly the address of a
// device (from 0xffe00000 on, 64 KiB each) or a word of the RAM.
func (r *random) number() uint32 {
	v := uint32(r.next())
	switch r.pick(8) {
	case 0, 1, 2:
		return 0xffe00000 | v&0x1f003c
	case 3, 4: // the GPIO and the UART
		return []uint32{0xfffc0000, 0xfff50000}[v>>31] | v&0x1c
	case 5:
		return 0x80000000 | v&0x1fff
	case 6: // turns a device on, with little else
		return 1 | 1<<(v>>27)
	}
	return v
}

// random is splitmix64.
type random struct {
	seed uint64
	// quiet: the programs hardly write any more.
	quiet bool
}

func (r *random) next() uint64 {
	r.seed += 0x9e3779b97f4a7c15
	z := r.seed
	z = (z ^ z>>30) * 0xbf58476d1ce4e5b9
	z = (z ^ z>>27) * 0x94d049bb133111eb
	return z ^ z>>31
}

func (r *random) pick(n int) int { return int(r.next() % uint64(n)) }

// An aig is a circuit of an AIGER file with a value of 64 runs for each
// variable. A literal is twice a variable, plus 1 if it is inverted.
type aig struct {
	in      int
	latches []uint32 // the next value of each
	start   []bool
	outs    []uint32
	ands    [][2]uint32
	v, now  []uint64
}

var errAIG = errors.New("miter.aig is no binary AIGER file that this reads")

// readAIG reads the binary form of AIGER 1.9 with inputs, latches that
// start at 0 or 1, and outputs.
func readAIG(b []byte) (*aig, error) {
	line := func() string {
		l, rest, _ := bytes.Cut(b, []byte("\n"))
		b = rest
		return string(l)
	}
	var vars, in, latches, outs, ands int
	if n, _ := fmt.Sscanf(line(), "aig %d %d %d %d %d", &vars, &in,
		&latches, &outs, &ands); n != 5 || min(in, latches, outs,
		ands) < 0 || max(in, latches, outs, ands) > 1<<24 ||
		vars != in+latches+ands {
		return nil, errAIG
	}
	g := &aig{in: in}
	ok := func(l uint32) bool { return int(l>>1) <= vars }
	for i := range latches {
		var next, start uint32
		self := uint32(in+i+1) * 2
		n, _ := fmt.Sscan(line(), &next, &start)
		if n < 1 || !ok(next) || start > 1 {
			return nil, fmt.Errorf("%w: latch %d", errAIG, self)
		}
		g.latches = append(g.latches, next)
		g.start = append(g.start, start == 1)
	}
	for i := range outs {
		var l uint32
		if n, _ := fmt.Sscan(line(), &l); n != 1 || !ok(l) {
			return nil, fmt.Errorf("%w: output %d", errAIG, i)
		}
		g.outs = append(g.outs, l)
	}
	delta := func() (uint32, bool) {
		var d uint32
		for i := 0; i < len(b) && i < 5; i++ {
			d |= uint32(b[i]&0x7f) << (7 * i)
			if b[i] < 0x80 {
				b = b[i+1:]
				return d, true
			}
		}
		return 0, false
	}
	for i := range ands {
		self := uint32(in+latches+i+1) * 2
		d0, ok0 := delta()
		d1, ok1 := delta()
		if !ok0 || !ok1 || d0 == 0 || d0 > self || d1 > self-d0 {
			return nil, fmt.Errorf("%w: gate %d", errAIG, self)
		}
		g.ands = append(g.ands, [2]uint32{self - d0, self - d0 - d1})
	}
	g.v = make([]uint64, vars+1)
	g.now = make([]uint64, latches)
	return g, nil
}

// reset goes back to power-up.
func (g *aig) reset() {
	for i, one := range g.start {
		g.now[i] = 0
		if one {
			g.now[i] = ^uint64(0)
		}
	}
}

func (g *aig) lit(l uint32) uint64 { return g.v[l>>1] ^ -uint64(l&1) }

// step runs a clock cycle and reports whether an output was 1.
func (g *aig) step(in []uint64) bool {
	copy(g.v[1:], in[:g.in])
	copy(g.v[1+g.in:], g.now)
	at := 1 + g.in + len(g.now)
	for i, a := range g.ands {
		g.v[at+i] = g.lit(a[0]) & g.lit(a[1])
	}
	for i, l := range g.latches {
		g.now[i] = g.lit(l)
	}
	for _, l := range g.outs {
		if g.lit(l) != 0 {
			return true
		}
	}
	return false
}

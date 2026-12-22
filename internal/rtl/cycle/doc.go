// Package cycle runs an RTL design (package rtl) cycle by cycle: the
// executable meaning of the IR, against which synthesis, inference,
// technology mapping and the model checker are tested.
//
//	p, err := cycle.Compile(d, d.Top, cycle.Options{})
//	m := p.New()
//	m.SetUint(p.Net("rst"), 1)
//	err = m.Tick(p.Net("clk"))
//	q := m.Get(p.Net("q"))
//
// # Values
//
// Every bit is 0, 1, x or z. x is "0 or 1, not known which": if an
// output is 0 or 1 although some inputs are x, it has that value for
// every choice of the unknown bits. Operators read z and - as x.
// Bitwise operators, equality and multiplexers keep what is certain (0
// and x is 0, and a multiplexer with an unknown select keeps the bits
// both inputs agree on). In a sum or product an x reaches its own bit
// and those above it. Ordering, shifts by an unknown amount, division
// with an unknown bit and division by zero give x in every bit.
//
// # Time
//
// Set changes inputs; Settle then brings the design to rest. All
// changes made before one Settle happen at the same instant, and the
// rules of docs/semantics.md (Q4) apply:
//
//   - A clock edge is a change from 0 to 1 (1 to 0 for a falling edge),
//     as in rising_edge. x to 1 is no edge.
//   - Registers and memory ports sample their inputs as they were
//     before the instant. An input that changes together with the clock
//     is seen at the next edge.
//   - Asynchronous resets are sampled after the change: a register whose
//     reset is active at the end of the instant holds the reset value.
//   - A clock may be derived: gated, or a register's output. It is
//     looked at only once the logic has settled, so there are no
//     glitches, and its registers and memory ports see the values from
//     before the registers and memories that made the edge changed.
//
// A latch passes its input while enabled; before the first Settle all
// latches hold their power-up value. A z in a power-up value is x.
// Logic in a combinational loop settles to the values that do not
// depend on its history and is x where there are none; a loop never
// hangs, and one that would take too long keeps more x (P7). A chain of registers that clock each other in a ring is cut
// off with ErrUnsettled.
package cycle

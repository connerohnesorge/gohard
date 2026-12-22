// Package rtl is the register-transfer-level IR that GoHard's synthesis
// front end produces (#72) and every hardware tool reads: inference,
// the netlist exporters, technology mapping, the model checker and the
// editor's inferred-hardware views. docs/rtl-ir.md is its
// specification, docs/semantics.md says what its values mean next to
// the simulator's.
//
// A Design holds Modules, one per specialisation of an entity. A Module
// is a graph of Nets (vectors with one driver) and Cells (word-level
// operators, registers, memories, instances). There are no processes: a
// VHDL process is already multiplexers and registers here. The operand
// of a cell is a Sig, a concatenation of slices of nets and constants,
// so slicing and joining take no cells.
//
//	b := rtl.NewBuilder(d, m)
//	clk, q := b.Port("clk", rtl.In, 1), b.Port("q", rtl.Out, 8)
//	b.Hint = "q"
//	next := b.Add(m.Sig(q), rtl.C(rtl.Uint(8, 1)))
//	b.Dff(q, rtl.Reg{Clock: m.Sig(clk), D: next})
//
// Validate checks a design; Encode and Decode convert it to and from
// its canonical text, which is the golden form and is hashed by
// Design.Hash. Flatten inlines the hierarchy, Resolver, Order and Loops
// walk the netlist, and Src and ParseSrc convert origins to and from
// Yosys's src attribute. Agree and Agreement are the agreement law
// every comparison of two models uses. The subpackage cycle runs a
// design.
//
// Everything here is a pure function of its arguments, and the text of
// a design does not depend on the order it was built in (P1).
package rtl

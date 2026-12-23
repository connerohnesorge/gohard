// Package export writes the model of a design (package model) for other
// tools (#93):
//
//	AIGER  AIGER 1.9 in binary (.aig) or ASCII (.aag)
//	BTOR2  word-level BTOR2
//	SMT2   an SMT-LIB 2 transition system in the form that Yosys's
//	       write_smt2 has, which yosys-smtbmc reads
//
// The writers are pure functions of the model: equal models give equal
// bytes.
//
// # What the files mean
//
// All three hold the system of ts.System.Determined: no state has a free
// first value. Where the design has one, an input "NAME.init" gives it
// in the first step, and the state "$first_step" says which step that
// is. A property is a bad state: reaching it refutes an assertion or
// hits a cover target. Assumptions are constraints. The cover target
// "$alive" is hit once the reset is over; if it cannot be reached the
// assumptions contradict each other and the other results mean nothing.
// Liveness is a justice property; SMT-LIB has none, so there it is only
// a function of the state.
//
// # Symbols
//
// Every input, state and property has a line in the symbol table with
// its kind, its hierarchical name and its place in the source:
//
//	c
//	gohard 1
//	i0 port rst rtl/a.vhd:4.5-4.8
//	l0 state q[0] rtl/a.vhd:9.10-9.11
//	b0 assert p1 rtl/a.vhd:20.3-20.30
//
// This is the comment section of an AIGER file, which also has the names
// as AIGER symbols. In BTOR2 and SMT-LIB 2 the same fields are a
// comment on the line before the object. Spaces and characters that
// these formats reserve are written as %XX in the names there. Several
// places are joined by "|", as in the src attribute of Yosys.
package export

// Package ice40 describes the primitives of the Lattice iCE40 family
// (#99): their ports, what they do as RTL modules for the cycle
// evaluator, and how long they take.
//
//	p, err := cycle.Compile(mapped, mapped.Top,
//		cycle.Options{Models: ice40.Model})
//
// Names, ports and parameters are those of Yosys's
// techlibs/ice40/cells_sim.v. testdata/rtl/oracle/cells.txt records how
// the cells of that file behave in Icarus Verilog; the tests compare the
// models with it (package icetest).
package ice40

// Package ts is the word-level transition system of the formal tools
// (#85, #93): what a design means step by step, with the clocks, resets
// and unknown values already resolved into inputs, states and a next
// state for each state.
//
// Package model builds a System from the RTL IR. Blast turns it into
// the and-inverter graph the engine checks, BTOR2 and SMT2 write it for
// other solvers. All three read the same system, so what an external
// solver says is about the model GoHard checks.
//
// Nodes are hash-consed: two equal expressions are one Node. The
// constructors fold constants and apply rules that never make a term
// larger; they do not depend on the order of anything but the calls
// (P1). A node of width w holds w bits, bit 0 the least significant.
package ts

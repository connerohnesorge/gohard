// Package aig is the bit-level model of the formal engine (#85): an
// and-inverter graph with latches, the shape of AIGER 1.9
// (https://fmv.jku.at/aiger/).
//
// A Graph holds inputs, latches (reset to 0, to 1 or free), AND nodes
// and, on top of them, properties (bad states and cover targets),
// invariant constraints, justice properties and fairness constraints.
// Every AND node comes after its fanins, so index order is a
// topological order.
//
// Semantics: a trace starts in a state the resets allow and applies one
// input vector per step. It counts only while every constraint holds,
// the last step included. A bad or cover property is reached at step k
// when its literal is true at k. A justice property holds on an
// infinite trace when each of its literals, and each fairness
// constraint, is true infinitely often.
//
// And and the other constructors hash structurally and simplify
// locally. Read keeps the nodes of a file as they are, so a model read
// back is the model written; Reduce returns the smaller graph the
// engines work on.
package aig

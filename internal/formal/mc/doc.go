// Package mc decides the properties of an and-inverter graph (#85):
// whether a bad state or cover target can be reached, and whether a
// justice property has a counterexample.
//
// Check runs three engines on the property's cone of influence:
// bounded model checking (BMC), k-induction with simple-path
// constraints, and IC3/PDR. They are pure jobs run through env.Jobs in
// rounds of growing step budgets, and the verdict is the one of the
// first engine in the list among those that finished in the earliest
// round, so it never depends on the job runner (P1, P3). Every engine
// stops at the step budget (P7).
//
// A Reached verdict carries a trace of the graph given to Check, which
// aig.Graph.CheckTrace has replayed on that graph, not on a reduced
// one. A Holds verdict carries a certificate that
// internal/formal/proof has accepted, on the given graph as well.
package mc

// Package proof holds the certificates of the formal engine's proofs
// (#85) and the small checker that validates them, the engine's oracle
// (P4). It does not import the engine: it encodes the model itself,
// plainly, and accepts an unsatisfiable answer of internal/formal/sat
// only after RUP has replayed every clause the solver learned. So a
// certificate that passes rests on this package and the graph alone.
//
// A Certificate is a list of clauses over the latches, the invariant,
// and a depth. Check asks for three things:
//
//  1. Initiation: the clauses hold in every reset state.
//  2. Consecution: from a state where they hold, a step under the
//     constraints leads to one where they hold.
//  3. Safety. With depth 0, no state where the clauses hold reaches
//     the property under the constraints. With depth k, k-induction
//     among the states where they hold: no reset state reaches the
//     property in under k steps, and k steps without it are not
//     followed by it. A unique certificate looks only at paths whose
//     states all differ in the latches the property depends on,
//     leaving out those the clauses make constant or equal to others.
//
// The text form is canonical: equal certificates of a graph have equal
// bytes (P1). It names a latch by its name when that is unique in the
// graph and by "#" and its index otherwise.
package proof

// Package sat is GoHard's incremental CDCL SAT solver (#85).
//
// It follows MiniSat's design (conflict-driven clause learning with
// two watched literals, assumptions and final-conflict cores) with
// Glucose's clause-quality measure and restarts, stable phases with
// best-phase saving, and vivification of learned clauses.
//
// A Solver is deterministic: the same calls give the same answers,
// models, cores and work counts on every platform. It starts no
// goroutine, reads no clock and draws nothing at random; activities
// are the only floating-point numbers and are only added, compared and
// scaled one operation at a time, so no fused operation can change
// them. Work is bounded by a Budget of conflicts and steps, where a
// step is a literal propagated or a clause visited (P7): Solve returns
// Unknown when it runs out, keeps what it learned, and can be called
// again to go on.
//
// A Tracer receives every clause a solver adds, learns and deletes. The
// learned ones are reverse unit propagation (RUP) consequences, which
// internal/formal/proof checks independently.
package sat

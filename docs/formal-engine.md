# Formal engine

The bit-level model checker behind GoHard's formal checks (#85), in
`internal/formal`. It takes an and-inverter graph with latches and says
of each property whether it can be reached. This page is for
contributors; the VHDL front end that makes the graphs and the
`gohard check --formal` command are separate work.

| Package | Holds |
| --- | --- |
| `aig` | the graph (inputs, latches reset to 0, 1 or free, bad states, cover targets, constraints, justice, fairness), hashing and two-level simplification, cone of influence, simulation and trace replay, liveness to safety, AIGER 1.9 reader and writer |
| `sat` | an incremental CDCL solver: assumptions, cores, work budgets, a trace of every learned clause |
| `mc` | `Check` and `CheckJustice`: BMC, k-induction and IC3/PDR as one portfolio |
| `proof` | certificates and their checker |

## What a verdict rests on

* **Reached** (an assertion refuted, a cover hit): the trace is replayed
  by `aig.Graph.CheckTrace` on the graph given to `Check`, not on the
  reduced one. Inputs that do not matter are 0. `Result.Shortest` says
  that no shorter trace exists.
* **Holds**: `Result.Proof` is a certificate, a list of clauses over the
  latches plus an induction depth. `proof.Check` encodes the model by
  itself and accepts an answer of the SAT solver only after replaying
  each learned clause by unit propagation, so it trusts neither the
  engines nor the solver. The certificate of a justice property is about
  `LiveToSafe(j)`.
* **Unknown**: the step budget or the BMC depth ran out. `Result.Safe`
  is the number of steps known to be safe.

The engines run in rounds of step budgets through `env.Jobs`; the
verdict is that of the first engine in the list among those that
finished in the earliest round. It does not depend on `-p`. A step is a
literal propagated or a clause visited in the SAT solver, about 40
million a second; no engine runs without a budget.

A certificate is text:

```
gohard-proof 1
model 0f3c…
property 0 "two tokens"
depth 0
clause !"tb.token[0]" !"tb.token[1]"
end
```

`Certificate.Stale` tells that it was written for another version of the
model; it is still a proof when `Check` accepts it.

## Benchmark

`go run ./tools/formalbench -abc yosys-abc DIR` runs the engine on each
AIGER file of a directory next to ABC's `pdr`; `-depth 10` measures the
on-save tier next to `bmc3`. The set of #85 is eleven files of
<https://fmv.jku.at/hwmcc20/hwmcc20benchmarks.tar.xz>, which states no
licence, so they are not in the repository:

BENCHTABLE

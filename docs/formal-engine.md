# Formal engine

The bit-level model checker behind GoHard's formal checks (#85), in
`internal/formal`. It takes an and-inverter graph with latches and says
of each property whether it can be reached. This page is for
contributors. [formal.md](formal.md) is for users of
`gohard check --formal`; `internal/formal/model` makes the graphs.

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
  `LiveToSafe(j)`. `mc.Check` runs it on the given graph before it says
  Holds, and says Unknown when the proof is too large to check.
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

## Limits

* BMC reaches the cost of a SAT problem that grows with the depth;
  k-induction next to other engines stops at 100 million steps.
* A model has at most 2^30 nodes, an unrolling 2^27 table entries.
* `Options.Budget` covers the engines. The search for equal registers
  before them has its own fixed budget of 20 million steps. So has
  each query of the certificate check after them: 2 billion steps, a
  variable costing 500.

## Benchmark

`go run ./tools/formalbench -abc yosys-abc DIR` runs the engine on each
AIGER file of a directory next to ABC's `pdr`; `-depth 10` measures the
on-save tier next to `bmc3`. The set of #85 is eleven files of
<https://fmv.jku.at/hwmcc20/hwmcc20benchmarks.tar.xz>, which states no
licence, so they are not in the repository:

Measured on 2026-12-22 on 4 shared virtual CPUs under heavy load
(1-minute load average 17 to 35, from other builds), ABC being the
`yosys-abc` of Yosys 0.72. Both columns were run one after the other
under that load; on a quiet machine each is about twice as fast.

| Benchmark | Verdict | GoHard, `-p 4` | ABC `pdr -T 60` | GoHard depth 10 | ABC `bmc3 -F 10` |
| --- | --- | --- | --- | --- | --- |
| simple_alu | safe | 1.42 s | 0.05 s | 0.00 s | 0.08 s |
| vcegar_QF_BV_itc99_b13_p10 | safe | 0.00 s | 0.06 s | 0.00 s | 0.11 s |
| cal21 | safe | 1.85 s | 0.08 s | 0.46 s | 1.36 s |
| elevator.4.prop1-func-interl | safe | 0.39 s | 0.11 s | 0.10 s | 0.07 s |
| zipcpu-pfcache-p01 | safe | 1.36 s | 0.36 s | 0.26 s | 0.10 s |
| vis_arrays_am2901 | unsafe, 17 steps | 0.39 s | 0.05 s | 0.72 s | 0.97 s |
| shift_register_top_w16_d8_e0 | unsafe, 17 steps | 7.94 s | 0.98 s | 0.22 s | 0.24 s |
| vis_arrays_buf_bug | unsafe, 19 steps | 5.99 s | 38.68 s | 0.06 s | 0.12 s |
| circular_pointer_top_w8_d16_e0 | unsafe, 20 steps | 36.50 s | unknown (56.6 s at load 1) | 0.28 s | 0.44 s |
| arbitrated_top_n2_w8_d16_e0 | unsafe, 19 steps | 39.52 s | unknown | 0.26 s | 0.30 s |
| brp2.2.prop1-func-interl | (unsafe) | unknown, safe to 52 | unknown | 0.06 s | 0.06 s |

GoHard solves 10 of 11 within 60 s and ABC 9 on a quiet machine, with
no wrong verdict. Over eight runs at depth 10 the slowest file took 0.61
to 0.97 s. On 39 other small files of the archive, 20 s each, GoHard
solved 24 and ABC 25, again without a disagreement.

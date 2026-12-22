# Checks of the synthesized design

These checks (#103) need the elaborated hardware: a loop through three
instances, or a width that a generic makes too small, is in no single
file. They report through the `synth/` codes.

There are two steps:

- `gohard check --synth`, and the editor after a save
  (`synth.check_on_save`), report what the structure of the hardware
  shows. No proof runs.
- `gohard check --synth --formal`, and the command *Prove properties* in
  the editor (`gohard lsp prove`), also ask the model checker of
  [formal.md](formal.md). A finding that is proved to be none goes away,
  or becomes a hint. One that has a run says so. Everything else stays,
  with `not proved` and the reason. The assertions and PSL directives of
  the design are decided in the same run, and a design without any is no
  error.

A proof holds for every run after the reset, for the same resets and
initial values as in [formal.md](formal.md): the log lists them, and a
finding that is proved names the reset, as in `it is proved, after a reset
by rst`. An input that clears registers at a clock edge is a reset only if
its name says `rst` or `reset`. If no reset is found, a proof holds for
every first state. What a run shows is repeated in the simulator before it
is an error; one that stops during the reset, with a first value that the
proof has chosen, stays a hint.

The work for each question is bounded, and that for all of them together
to ten times `formal.step_budget` (once more for the initial values). It counts
work and not time, so the answer does not depend on the machine; a larger
design says `not proved` more often. What comes after the end of the
common budget is not looked at: the line `synth top:` counts it, and a
larger `formal.step_budget` goes further. Loops are decided in any case.
The assertions and PSL directives have the budget of `formal.step_budget`
each, however many there are.

| Check | Code | Structure | Proof |
|---|---|---|---|
| Drivers across the hierarchy | `synth/multi-driver` | two drivers that are always on: error | three-state drivers that are on together with different values: error with a trace, or a warning if not decided |
| Sensitivity list | `synth/sensitivity-list` | the logic of a process reads a signal that the list omits: warning | the value never matters: no finding. Else a trace in which nothing in the list changes but the result does |
| Loops | `synth/comb-loop` | error, with the places on the way | never closes: hint |
| Widths | `synth/truncation` | a `resize`, `to_unsigned` or `to_signed` whose size depends on a generic drops bits: hint | never drops a digit that counts: no finding |
| Runtime checks | `synth/range-check` | nothing | an index, a value, a slice or a divisor out of range: error with a trace; not decided: hint |
| State machines | `synth/unreachable-state`, `synth/dead-end-state` | hints ([inference.md](inference.md)) | a state is never entered, or there is no way back to the first state: hint |
| Initial values | `synth/initial-value` | a register has a written initial value and keeps it, but no reset, and others in the module have one: hint | no output depends on it: no finding. One does: warning |

## What they do not cover

- **Drivers.** Signals of an unresolved type are
  `sema/multiple-sources`, for every design unit. Two drivers that are
  always on are found without a proof only if neither is a constant, since
  `'H'` and `'L'` are not told from `'1'` and `'0'`. What a unit without a
  body drives is not known: such a port takes part in no conflict that is
  found by structure.
- **Sensitivity lists.** Only signals that logic, a latch, a clock or an
  asynchronous reset reads. A clocked process whose list has too much is
  not reported. A proof says that the omitted signal has no part in the
  result; that a signal has one and still never changes is no proof, since
  a process that has not run since the start may show an older value. A
  trace is given only if the simulation shows an old value in it. Not
  every wrong list has one: one that a signal in the list hides at every
  clock edge has none, and keeps the warning. The check looks at the
  processes of this elaboration and replaces `lint/sensitivity-list` in
  them; a process in a `generate` that this top does not have, or one
  with nothing but assertions, keeps the lint rule. In a process that it
  does have, a branch that a generic switches off reads nothing.
- **Loops.** Loops through a transparent latch, as of a ring oscillator, or
  through an asynchronous load are not reported. Loops through a memory, a
  three-state bus, a unit without a body or a vendor primitive are not
  decided, and a loop inside such a unit is not seen. A stand-in model has
  the loops of the model. *Never closes* means that each signal of the loop
  gets one value whatever value the loop starts with. It says nothing about
  glitches on the way, nor about the time before the reset. A loop that
  needs `x and not x = '0'` to be harmless keeps its error. While one loop
  is left, the other proofs of the design are not reported.
- **Widths.** Only conversions in units with generics whose text depends
  on one, directly or through a constant. A `resize` to a width that is
  written as a number is taken as intended. Assignments
  between vectors of different lengths are errors of the analysis.
- **Runtime checks.** Those of integers, enumerations, array indexes,
  slices, divisors (also of vectors) and conversions to them, in
  processes, concurrent statements, port maps and the arguments of
  `ieee.numeric_std`. In a port map that is the value of an expression or
  of a type conversion, and with `lenient: true` also that of a signal
  whose range does not fit the port. Without it such a port map is a
  `sema/static-error`, and nothing is left to prove. An output port whose
  type is an array or a record is not covered. They are checked for the settled
  values of each cycle and not between two delta cycles, where a
  simulation can stop too. A run
  that violates two checks stops at the first, so the second one is `not
  proved` until that is repaired. Not covered: the exponent of `**`, the
  length checks of array assignments that elaboration decides, and the
  metavalue warnings of `ieee`.
- **State machines.** Only those of
  [inference.md](inference.md). A state that is proved to be unreachable
  is reported at its literal; for an `error` state that is good news, so it
  is a hint. A dead end is only reported if some other state
  does lead back: a machine that leaves its first state once and for all
  is meant to. The ways out of a state that no proof excludes count as
  possible, so a missing finding is no proof.
  With a synchronous reset that is not found, as it has logic in front
  ([formal.md](formal.md)), a run may start in any state, and what the
  structure shows of unreachable states stays `not proved`.
- **Initial values.** Registers whose initial value is written and that
  hold it, for want of an enable or by feedback; one that is loaded at each
  clock edge forgets it. Memories and latches are left out. A reset is
  known by its name (`rst`, `reset`), as for `synth/reset-mismatch`. Not
  decided: a register that reaches a clock, a three-state bus or a unit
  without a body. That the value does not reach an output says nothing
  about assertions inside the design.

## Findings on NEORV32

Counted on `testdata/neorv32` with the top `neorv32_top` in the
configurations `up5k` and `full` of `internal/synth/neorv32_test.go`, and in
one with the serial shifter of the `Zbb` extension
(`--generic RISCV_ISA_Zbb=true --generic CPU_FAST_SHIFT_EN=false`), by
`gohard check --synth`. Each finding was compared with the source.

| Check | `up5k` | `full` | serial shifter | False |
|---|---|---|---|---|
| Drivers | 0 | 0 | 0 | 0 |
| Sensitivity list | 0 | 0 | 1 | 0 |
| Loops | 0 | 0 | 0 | 0 |
| Widths | 0 | 0 | 0 | 0 |
| State machines | 0 | 0 | 0 | 0 |
| Initial values | 0 | 0 | 0 | 0 |

The one finding is right: `serial_shifter_ctrl`
(`neorv32_cpu_alu_bitmanip.vhd:336`) reads `shifter_cnt_max`, which its
list omits.

With `--formal` the state machines of the processor are at the limit of
the budgets: of the 33 questions about them in `up5k`, 17 are answered (in
2 minutes of CPU time) and none gives a finding. In `full` the common
budget ends after 6 minutes, before 477 of 522 questions. A proof about a
state machine is of use in the design of a unit, less so in that of a
whole system.


# Formal checks

`gohard check --formal` decides, without a testbench, whether the
assertions of a design can fail and whether its cover directives can be
hit (#85). It takes the unit `--top`, with `--generic NAME=VALUE`, or
every design top of the project. With `--synth` it also decides what
synthesis found by structure: [synth-checks.md](synth-checks.md).

```console
$ gohard check --formal --top arb
arb.vhd:35:3: error[formal/refuted]: fair can fail in clock cycle 2:
"port 1 starves" (trace .gohard/traces/arb-fair.trace)
gohard: formal arb: 1 proved, 1 refuted, 1 covered
```

| Outcome | Report |
| --- | --- |
| an assertion is proved | only counted; the certificate is `.gohard/proofs/<top>-<property>.proof` |
| an assertion is refuted | error `formal/refuted`; the counterexample is `.gohard/traces/<top>-<property>.trace` |
| an implication is proved, but nothing meets its left side | also hint `formal/vacuous` |
| a cover is hit | only counted; its trace is in the same place |
| nothing can hit a cover | warning `formal/cover-unreachable` |
| neither | warning `formal/unknown` with the reason |
| the simulator does not repeat a counterexample | `formal/replay-mismatch`, a bug of GoHard, exit 2 |

`formal/vacuous` is about PSL assertions of the forms `a -> p`,
`{s} |-> p` and `{s} |=> p`, under `always` and `abort` or not. Such an
assertion says nothing: often a value in it is wrong, or an assumption
forbids too much. Whether its left side is met is asked only after the
proof, with the same budget. The proof is right either way; without an
answer a line of the output names the assertion.

A proof is only reported after a separate checker accepted its
certificate. A certificate from an earlier run is checked again and
saves the search; one of a changed design does not count. Every
counterexample and cover trace is repeated in the simulator first. See
one again with

```sh
gohard check --sim --tb arb --replay .gohard/traces/arb-fair.trace
```

## What is checked

* PSL `assert`, `cover`, `assume` and `restrict` with a clock that is an
  edge, in the subset that the simulator runs. Strong operators are
  checked on runs without an end too: a counterexample is then a run that
  repeats a part for ever.
* That no two enabled drivers of a tri-state signal differ, named
  `<signal>.drivers`.
* VHDL assertions and reports of severity `error` or `failure`, in
  processes that synthesis accepts and as concurrent statements. One at a
  clock edge is checked at that edge, any other whenever the signals have
  settled; a glitch between delta cycles does not count.

An assumption of an instance inside the design is proved, not assumed,
and a `restrict` there is ignored.

What cannot be checked gives `formal/unknown`, never silence: a condition
on `U`, `X` or another value that hardware does not have, an assertion in
a function or in a process that does not run at every change, a clock
that is no edge, a severity below `error` on a directive.

## What a proof takes for granted

The rules are in [semantics.md](semantics.md). In short:

* An input has any value of its type in every cycle, from the start.
* Reset inputs that registers use directly are active first; monitors and
  verdicts begin after that. `formal.reset` changes it, and an `assume`
  about the reset replaces it.
* A synchronous reset is an input that gives a register a constant at
  one of its levels only, whatever the other signals are. If the
  synthesis folds it into the other gates, as with `if rst then s <=
  idle; else case s is ...`, it is found all the same. With logic in
  front of it, as in `rst and enable`, it is not found; the run of a
  refuted assertion then starts in a state that the reset would have
  left. An input that does it at one level for one register or latch and
  at the other for another is no reset, also if only the values of the
  logic show it, and neither is one for which that is too hard to decide.
  Against a reset each bit counts as a register, so a field of a record
  does, and so does the register of a memory's read port. What a register
  loads counts for the time in which its own asynchronous reset is not
  active.
* A reset that an enable gates, as in `if en then if rst then ...`,
  counts if nothing else is a reset, gated or not, at the other level.
  If the synthesis folds it into the other gates it is not found.
* A reset may pass through registers that only copy it, as in a
  synchronizer (at most eight, without an enable or a reset of their
  own). It is active for one edge more for each of them.
* Any input that alone decides whether a register is loaded with a
  constant at a clock edge looks like a synchronous reset: `if clear =
  '1' then n <= 0`. It is taken for one only if its name says `rst` or
  `reset` (`first`, `burst`, `worst` and `thirst` do not). Else no run
  would start without a `clear`, and a proof would not cover hardware
  that starts before the first one. In a record the name of the field
  says it, also through arrays and other records: `ctl.rst` is a reset
  and `rst_ctl.start` is none. Each run lists
  the resets and what is none: `resets: none found; not clear, as the
  name does not say reset`. An asynchronous reset counts whatever its
  name is if registers use the input directly. Through a register the
  name has to say it, as any data may take that way.
  An asynchronous load, as in `if load = '1' then q <= d; elsif
  rising_edge(clk) ...`, is a reset only if its name says so too: else no
  run would start without the `load`. A bit that it gives a constant is a
  register with an asynchronous reset. Whatever its name is, an input that
  loads at one level and resets at the other is no reset. `formal.reset: free`
  takes no input for a reset, and neither is one that an assumption
  reads, unless the assumption is true whatever its value is.
* A register without a reset or a declared value starts with any value
  of its type. A declared value counts only if the hardware loads it. By
  default the `targets` of the project say so: those whose `top` is the
  unit or may contain it, or else all of them. A top may contain what its
  source names, directly or not, whatever the generics and the binding
  are, and one that the project does not have may contain anything. If
  all those targets are iCE40 parts, registers and
  memories start with the value that their declaration writes. Latches,
  which cannot be loaded, start with any value, and so does what has only
  the default of its type, such as the first literal of an enumeration:
  GHDL, a front end of `gohard impl`, drops it. For other parts, and without a target, declared values are
  free. `formal.initial_values: free` or `declared` decides it for every
  target. Each run says which rule applied and why:
  `declared initial values are free (no target is configured)`.
* A signal that no statement can ever load is no register: it is the
  constant of its declaration, whatever `formal.initial_values` says.
* The reset value of a register counts as declared too if the reset does
  not bring it there first, for example since an `assume` keeps it off,
  logic is in front of it, an enable gates it or the register's clock
  stands still during the reset.
* An asynchronous reset may be released at the very moment of a clock
  edge. A register that samples the reset then sees its old value, while
  one that it resets already loads, with or without what its own logic
  still sees of the reset. The same goes for the inputs of a reset with
  logic in front of it. What a register reads by a signal changes one
  delta cycle later than what it reads directly, so it may see a part of
  the change only: with `t <= not rst`, a `q <= t xor not rst` loads 1
  in a simulation. What is true but for such runs is
  `formal/unknown`, and the reason says so.
* A signal that logic drives has the value of its declaration in a
  simulation until the logic has run at time 0. With

  ```vhdl
  signal r, q : std_logic := '1';
  ...
  r <= '0';
  process (all) begin
    if r = '1' then q <= '0'; elsif rising_edge(clk) then q <= q; end if;
  end process;
  ```

  the simulation clears `q`, and hardware, which has no register for `r`,
  does not. If declared values count, `assert always q = '1'` is neither
  proved nor refuted but `formal/unknown`, with this as the reason. The
  same goes for a latch, and if `r` is a register whose reset is always
  active, as synthesis makes it a constant. It also goes for what a
  clock loads by an edge that it has for this reason, as with `signal
  ck : std_logic := '0'` and `ck <= '1'`, or `ck <= not div` where `div`
  starts at `'0'`. A directive with such a clock does not count that edge.

  A counterexample starts after that moment. If its simulation does not
  show it, it runs again with the signals that logic drives, such as
  `r`, at the values that they settle at, and its trace has these values
  too.
* A signal follows what drives it one delta cycle later. With `b <= a`, a
  reset by `b = '1' and a = '0'` is active for a moment in a simulation
  when `a` falls. A proof has no such moment, and hardware may have one. A
  counterexample that a simulation does not show for this reason says so.
* A trace cannot hold the first contents of a memory. If a violation
  needs them it is reported with the note that a simulation does not
  show it.
* An unknown value is any 0 or 1. So is each `X` or `-` that the design
  writes: a proof does not choose it, as synthesis does.
  A simulation can be given one that is the value of a whole signal: one
  that nothing drives, or that the two-way port of a black box drives. A
  violation that may need any other is reported with the note that a
  simulation does not show it.
* A simulation ends with an error if an index, a slice, a divisor or an
  integer is out of range. A proof says nothing about what comes after
  that. `gohard check --synth --formal` looks for such errors
  (`synth/range-check`).
* Memories over 65536 bits are not modelled: what a design reads from
  them is any value, so a counterexample may not be real and is reported
  as unknown.
* Assumptions under which every run comes to an end, at the start or
  later, prove nothing: what they would prove is `formal/unknown`. So is
  all of it if the budget ends before a run is found that goes on for
  ever; the reason names `formal.step_budget`. A set that stops only some
  runs is not reported.
* A directive without `always` or `never` counts from the first clock
  edge after the reset. A simulation counts from its first edge, which
  is during the reset, so it may not show the violation.

`formal.depth` bounds one of the engines and `formal.step_budget` the
work of each. The budget counts work and not time, so a verdict is the same on every machine and
at every `-p`.

## Covers

`gohard check --sim` asks the engines about each cover that no testbench
hit, with a small budget: `sim/cover-miss` becomes a hint with a trace
that hits the cover, or `formal/cover-unreachable`. Without an answer, or
in a design that cannot be synthesized, it stays a warning. A trace may
start in a state that the declarations do not give (see above). `gohard formal gen-tests --out tests` writes
the traces of all covers that can be hit, to be committed and run with
`--replay`.

## In the editor

A design top with something to prove has the lens "Prove properties of".
Then each property has one: "proved", "refuted: open counterexample",
"covered: open witness", "unreachable (proved)", or how many steps are
known to be safe. The answer of "Prove properties of" and the log also
have the resets and the rule for initial values. Opening shows the simulation of the counterexample in
the waveform viewer, in Surfer with the cursor at the violation, and
"Debug this run" opens it in the debugger, to step back from there
([editors.md](editors.md#proofs)). The outcomes are diagnostics with the
source `gohard-formal`, a proof as a hint, until a file or the
configuration changes. The editor allows a twentieth of the default step
budget for each property.

`formal.on_save: true` proves the changed tops on every save,
`formal.on_save_depth` steps deep; what is left undecided then is only in
the lens. The server goes on answering while it proves: the
engines stop for other work every few million steps, about a tenth of a
second on a free machine, also in the check of the assumptions. `gohard lsp prove` and `gohard lsp counterexample` do the same
from a shell.

Proofs on save are off by default, as they do not meet the bound of #85
(95% of the saves below 1 s) on a large design. `go test ./internal/server
-run xxx -bench ProofOnSave` measures both, from the save to the last
verdict, and the longest time without an answer in it. On 2026-12-22, on
4 shared virtual CPUs at 2.3 GHz with a 1-minute load average of 41, so
about ten programs for each CPU:

| Design | Properties | Saves | Median | 95% | Longest slice, median | 95% |
| --- | --- | ---: | ---: | ---: | ---: | ---: |
| `arb`, one register | 5 | 100 | 18 ms | 66 ms | 8 ms | 28 ms |
| `neorv32_cpu`, default generics | 6 and 2 assumptions | 20 | 3.4 s | 4.2 s | 0.54 s | 0.69 s |

The longest slice of the second is the synthesis, which is not divided.

## Other tools

`gohard formal export --format aiger|btor2|smt2` writes the same model
for other provers. Its symbols and comments carry the path of each input,
register and property and its place in the source. Assertions are bad
states; the AIGER symbols of covers begin with `cover `. A register that
starts with any value takes it from an input `NAME.init` in the first
step, as some tools read free resets wrongly. The SMT-LIB file is in the
form of Yosys' `write_smt2`, for `yosys-smtbmc`.

`tools/oracle formal` records that ABC, Bitwuzla and SymbiYosys agree
with the verdicts, and with the first two also on the length of each run.

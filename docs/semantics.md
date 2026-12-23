# One semantics for simulation, RTL IR and proofs (#78)

Status: **approved by Conner on 2026-12-22**, the changes for the formal
engine on 2026-12-23. The value table and the agreement law are code in
`internal/rtl`; the cycle rules are `internal/rtl/cycle`. The formal engine
(#85, `internal/formal`, [formal.md](formal.md)) follows what is said about
proofs here.

Every example is a file in `internal/rtl/testdata/semantics`, with a
testbench and with the IR of the design written by hand. `TestAgreement`
simulates each one, replays the run on the IR and pins the verdicts.
The GHDL and Yosys columns were recorded once, by a developer, with
GHDL 6.1, Yosys 0.72 and SymbiYosys 0.71 (`mode bmc`, `depth 6`,
`smtbmc z3`, and `mode prove`, `abc pdr`, which agreed
wherever both ran).

## The value table

| `std_ulogic` | IR | Hardware must match | Weak | Meaning |
| --- | --- | --- | --- | --- |
| `U` | `x` | no | | never assigned |
| `X` | `x` | no | | conflict or unknown |
| `0` | `0` | yes | | |
| `1` | `1` | yes | | |
| `Z` | `z` | yes | | nobody drives |
| `W` | `x` | no | weak | conflict of weak drivers |
| `L` | `0` | yes | weak | |
| `H` | `1` | yes | weak | |
| `-` | `-` | no | | the designer does not care |

This is `rtl.StdTable`, the only such table; `rtl.FromStd` converts. The
IR has no `U` and no weak values. A check that needs the difference, for
example between `U` and `X`, reads the columns of the table or the
register's `InitFrom`, not the IR value. Enumerations, integers and
composites are encoded with their IR type, so they are always defined.

## Q1: X

**An unknown bit is 0 or 1, and nobody may assume which.**

* Evaluator: `x` is a value. If an output is 0 or 1 it has that value
  for every choice of the unknown bits. The reverse does not hold: `r
  xor r` is x.
* Proof: every x is a fresh free input, one for each constant bit and
  cycle and one for each uninitialised register bit in the first state.
  This is sound for safety properties. It can refute a property of a
  value the hardware never uses, which is the wanted warning.
* Synthesis may choose any value for `x` and `-`. The choice refines the
  model, so what was proved still holds.
* `'0'` for x is rejected: it proves `r = '0'` for a register that
  powers up unknown. A two-rail (value, known) encoding is not needed
  for safety; X-propagation checks (#103) can add one.

SymbiYosys does the same: its preparation script runs `setundef
-undriven -anyseq` and `formalff -ff2anyinit`.

```vhdl
signal r : std_logic;                           -- q1_free_x.vhd
...
if rising_edge(clk) then
  if load = '1' then r <= d; end if;
end if;
known <= '1' when r = '0' or r = '1' else '0';
a_known : assert always known = '1';
a_low   : assert always r = '0';

y <= '1' when sel = '1' else '-';               -- q1_const_x.vhd
a_zero : assert always sel = '1' or y = '0';
a_one  : assert always sel = '1' or y = '1';
```

| Assertion | GoHard simulator | GHDL synthesis and Yosys | Rule here |
| --- | --- | --- | --- |
| `a_known` | fails: `U = '0'` and `U = '1'` are both false | proved | proved: a bit is 0 or 1 |
| `a_low` | fails | refuted | refuted |
| `a_zero` | fails: `-` is not `0` | refuted | refuted |
| `a_one` | fails | refuted | refuted |

`a_known` shows the price: a property about metavalues has no meaning in
hardware. In the simulator it can fail while the proof holds. The
comparison in the netlist is about two values, as GHDL's is.

## Q2: Z and resolution

* `z` exists only on tri nets. Any other operator, and a register, reads
  it as x.
* A tri net has the value of its enabled drivers: `z` if none is
  enabled, their value if they agree, x if they differ or an enable is
  unknown.
* Proof: a tri net inside the design is modelled, not rejected. It adds
  the obligation that no two enabled drivers differ, and its value is
  free while nobody drives it. At a top-level port the outside world is
  a further driver, which is free.
* Whether an internal tri-state bus deserves a diagnostic on FPGA
  families that have none is for the synthesis checks (#97).
* Other resolved signals with several drivers are `synth/multi-driver`;
  unresolved ones are `sema/multiple-sources`.

```vhdl
wires <= a when en_a = '1' else 'Z';            -- q2_bus.vhd
wires <= b when en_b = '1' else 'Z';
if rising_edge(clk) then y <= wires; end if;
a_one_driver : assert always not (en_a = '1' and en_b = '1');
```

| Case | GoHard simulator | GHDL synthesis and Yosys | IR |
| --- | --- | --- | --- |
| one driver | y = `1` | two `$tribuf`; `check`: "multiple conflicting drivers"; the proof stops with "Found multiple drivers" | 1, equal |
| both, 1 and 0 | y = `X` | after `tribuf -formal`: conflict assertion refuted | x, refined |
| none | y = `Z` | after `tribuf -logic` the bus is a `$pmux` | x, **unknown** |

In the last row the simulator keeps a `Z` in a register, which no
hardware can. The law reports it on purpose: the design reads a bus that
nobody drives.

## Q3: Reset and power-up

* **Default: the reset is inferred.** The registers name their reset
  signals (`Rst`, `RstLow`). The proof starts with the resets of the top
  module active for at least one edge of each clock, then releases them.
  A register with a synchronous reset only says that an input clears it
  at an edge, which a design may also do while it runs. So such an input
  counts only if its name says `rst` or `reset` (`TestResets`), and only
  if no register or latch gets a constant at its other level alone. An
  asynchronous load, which gives a register the value of a signal and not
  a constant, is a reset only by its name too.
  [formal.md](formal.md#what-a-proof-takes-for-granted) has the exact
  rules, and `TestResetJudge` checks them without the code that finds
  the resets.
* **The user can replace it** with PSL `assume` on the reset input. A
  configuration key is left to #85.
* **Before the reset** a register holds what the power-up rule says:

  | `InitFrom` | Simulator, synthesis | Proof |
  | --- | --- | --- |
  | `reset` | the value | the value if the reset sequence reaches the register; else like `declaration` |
  | `declaration` | the value | free (`cycle.Options.FreeInit`) unless the target loads it, as below |
  | none | `U`, unknown | free |

* **Whether the target loads a declared value** is what the project's
  `targets` say: those that may build the unit, since their `top` is it
  or contains it, or else all. If every one is an iCE40 part the value counts: registers start at 0 there, the
  mapper inverts one that starts at 1, and block RAM has contents. For the
  first few microseconds after configuration a block RAM can still read as
  zero ([export.md](export.md#equivalence)); proofs do not cover reads in
  that time. The value of a latch is lost (`synth/init-ignored`,
  [techmap.md](techmap.md)) and stays free. So does a value that no
  declaration writes but only the type gives: GHDL, a front end of
  `gohard impl`, drops it for signals. For any other part, and
  without a target, it is free. `formal.initial_values: free` or
  `declared` overrides this, and every report names the rule that
  applied (`TestInitialValues`).
* A latch holds its power-up value until its enable is known.
* A register without reset and init is free in the first state and stays
  so until it is loaded.

A type without metavalues has an implicit default: an enumeration starts
at its leftmost literal in every VHDL simulator. GHDL writes no power-up
value for it. The IR records it as `declaration`, so that proofs treat
it as free and the simulator's value is still known.

The value is that of the driver: a register that drives a port of an
entity or block starts with the default of that port, not with that of
the signal outside, and so does the signal from time 0. A port of mode
out that nothing drives has its default for good, in the simulator and
in the netlist.

```vhdl
type state_t is (idle, run);                    -- q3_init.vhd
signal with_default : std_logic := '1';
signal without      : std_logic;
signal state        : state_t;
-- each register only ever loads '1', '1' and idle
a_default : assert always with_default = '1';
a_without : assert always without = '1';
a_state   : assert always state = idle;
```

| Assertion | GoHard simulator | GHDL synthesis and Yosys | Rule here, `FreeInit` off / on |
| --- | --- | --- | --- |
| `a_default` | holds | proved (`init 1'1`) | proved / refuted |
| `a_without` | fails (`U`) | refuted | refuted / refuted |
| `a_state` | holds | refuted: no `init` | proved / refuted |

## Q4: Time and clocks

The model is a sequence of **instants**. At each one some inputs change
and the design settles; there are no delta cycles and no delays.

* An edge is a change from 0 to 1 (1 to 0 for a falling edge), as in
  `rising_edge`. A change from x is none.
* Registers and memory ports take their inputs from before the instant.
  An input that changes together with the clock is seen at the next
  edge. VHDL agrees if the input is assigned in answer to the edge, one
  delta later. If a testbench assigns both in one delta cycle, the VHDL
  register loads the new value: the law reports a mismatch.
* An asynchronous reset is taken from after the change. If it is
  released together with the edge, the register loads D, as the VHDL
  process does (measured in GoHard and GHDL). Yosys's `async2sync`
  keeps the reset value instead. Real hardware violates its recovery
  time there, so a design must not depend on it. What is true
  only if the reset input changes before or after an edge is unknown to
  a proof, with that as its reason (`TestResetAtEdge`).
* Proof with one clock: one step is one active edge, if that is shown
  to lose nothing. With several clocks, latches, or state that changes
  between edges by more than the pulse of a reset, one step is one
  instant and the clocks are free inputs with constraints: SymbiYosys's
  [`multiclock on`](https://yosyshq.readthedocs.io/projects/sby/en/latest/reference.html).
  Declared ratios only add constraints. This is the default when more
  than one clock is found.
* Not in the model, so a diagnostic and never a guess: `after` with a
  delay, `wait for`, and processes that need more than one edge per
  step.

A clock made from other signals is looked at once the logic is at rest.
Its registers and memory ports see the values from before the registers
and memories that made the edge changed, but an input that changed with
the first clock is seen with its new value; with a clock gated from inputs
that is the state before the instant. VHDL can differ: every signal
assignment in a clock path adds one delta cycle.

```vhdl
clk_copy <= clk;                                -- q4_delta.vhd
if rising_edge(clk)      then q1 <= d;  end if;
if rising_edge(clk_copy) then q  <= q1; end if;
```

| d = 1 | GoHard simulator | GHDL synthesis and `synth_ice40`, Verilog simulation | IR |
| --- | --- | --- | --- |
| q after 1 edge | `1` | `0` | 0, **mismatch** |
| q after 2 edges | `1` | `1` | 1, equal |

GHDL's own simulator agrees with GoHard's. The simulation shows one
register, the chip has two: a real simulation and synthesis difference
that the law must report.

## Q5: Inputs, assume and restrict

* A top-level input is free in every cycle.
* `assume` limits the proof to runs in which it holds in this and every
  earlier cycle. `restrict` does the same but is never an obligation
  when the module is used inside another design.
* Simulation does not enforce them. GoHard ignores `assume`; GHDL's
  simulator reports a violated one.
* An assumption that no input can meet makes every proof hold. The
  engine must report that case, not "proved".
* Initial states and assumptions are part of the reset sequence of Q3.

```vhdl
if rising_edge(clk) then b <= req; end if;      -- q5_assume.vhd
a_free : assert always b = '0';
no_req : assume always req = '0';
```

| Case | GoHard simulator | GHDL synthesis and Yosys | Rule here |
| --- | --- | --- | --- |
| with `no_req` | `a_free` fails: the testbench sets req = 1 | proved: such a run is not in the model | proved |
| without `no_req` | `a_free` fails for req = 1 | refuted | refuted |

## Q6: The agreement law

> Give the reference and the implementation the same inputs at the same
> instants. At every register, output and property, whenever the
> reference is defined, the implementation has the same value. Where
> the reference is `U`, `X`, `W` or `-`, any value is allowed.

It has one direction: the implementation refines the reference. It is
EQY's
[safe replacement](https://yosyshq.readthedocs.io/projects/eqy/en/latest/xprop.html),
where an x in the gold design matches any value of the gate design.
Every consumer uses this rule and this code:

| Reference | Implementation | Used by |
| --- | --- | --- |
| simulator | IR | synthesis (#75) |
| IR | mapped netlist | technology mapping (#99) |
| GHDL's netlist | IR | the `equiv` recordings (#94) |
| simulator | counterexample or unrolled model | formal (#85) |

`rtl.Agree` compares one value of the simulator, `rtl.Refine` two IR
values, and `rtl.Agreement` collects a run. `rtltest.Replay` does it for
a whole simulator trace.

| Verdict | Reference | Implementation | Law |
| --- | --- | --- | --- |
| equal | defined | the same | holds |
| refined | `U` `X` `W` `-` | any | holds |
| unknown | defined | x | does not hold |
| mismatch | defined | another value | does not hold |

**Unknown** is possible only if the implementation has an x of its own,
as the cycle evaluator does. The simulator then decided something from a
metavalue: `if s = '1'` with s = `U` takes the else branch. A two-valued
implementation may take the other one. So the law has a precondition:

> No condition, address or clock depends on a `U`, `X`, `W`, `Z` or `-`.

A design meets it once its reset is complete. `Agreement.AllowUnknown`
(or `UnknownUntil`, for the samples before one)
accepts these verdicts, and only for samples from before that point. A
two-valued implementation cannot show the difference, so compare from
the end of the reset on, or run the evaluator beside it.

```vhdl
s <= sel;                                       -- q6_optimism.vhd
if s = '1' then q <= '1'; else q <= '0'; end if;
```

| | GoHard simulator | GHDL synthesis and Yosys | IR |
| --- | --- | --- | --- |
| first edge, s = `U` | q = `0` | q loads s, which is free | x, **unknown** |
| second edge, s = `1` | q = `1` | 1 | 1, equal |

**Properties.** An `assert`, `assume` or `cover` cell is read in a
settled state while its enable is 1. A clocked PSL directive samples its
operands like a register, from before the edge. On every finite trace
the proof model must give the verdict of `internal/elab/psl`; what
happens after the end of the trace is only the model checker's to say.
`TestPropertiesAgree` (`internal/synth`) and `TestMonitorIsRunner`
(`internal/elab/psl`) check it.

**As a test.** `TestAgreement` holds the law on the counter, FSM and RAM
examples and pins where each example above breaks it.
`TestReplayFindsBugs` changes the counter's IR and expects a mismatch.
`TestRefinement` checks on random designs that replacing x inputs by 0
or 1 never changes a defined output, which is Q1's rule.

## What was decided

1. The table, with `Z` as a defined value (Q2, last row).
2. `declaration` power-up values free by default in proofs, unless the
   target loads them (Q3).
3. An inferred reset sequence that `assume` can replace (Q3).
4. Clock edges at rest without delta cycles (Q4), so that `q4_delta` is
   a mismatch, not an accepted difference.
5. The law and its precondition (Q6).

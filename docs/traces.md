# Comparing and replaying traces

`gohard check --sim` stores the trace of each run as
`.gohard/traces/<tb>-<seed>.trace`. Two commands work on such traces and
on the captures and counterexamples other tools write in the same
format.

## Compare: `gohard trace diff A B`

It prints the first difference, or with `--all` every one, and exits 0
when the traces are the same, 1 when they differ and 2 when they cannot
be compared. `--format json` gives the report for programs.

| `--mode` | Compares |
| --- | --- |
| `exact` (default) | every change and event of every delta cycle, with its process |
| `settled` | the value each signal has at the end of each time step |
| `sampled` | the values just before each edge of `--clock SIGNAL`, which are the ones a register loads; edge 1 of A against edge 1 of B, whatever their times |
| `gold` | as `settled`, or as `sampled` with a `--clock`, but an unknown bit (`U`, `X`, `W`, `-`) in A matches anything |
| `gate` | the same for an unknown bit in B |

`gold` and `gate` are `-sim-gold` and `-sim-gate` of the Yosys pass
`sim`, with A as the simulation; they also read `L` as `0` and `H` as
`1`. `--falling` samples at falling edges. A value that a capture did
not observe is not compared, and one capture may cover fewer edges than
the other trace has. Signals that only one trace has are listed, and
so are the elements that the slices of a map leave out; look at the list
before you trust a `same`, or give `--strict`, which makes each of them a
difference. In `exact` every change of one is a difference already. A
signal with another width in the other trace is a difference in every
mode. When no signal has a value in both traces, nothing was compared:
that is an error, never `same`. The one exception is `exact` on two
traces that declare processes but no signal at all, as of a testbench
with only variables: it still compares the processes, events and end
times.

`-o OUT.fst` writes both traces to one FST file, below the scopes `a` and
`b`, to look at them together in a waveform viewer.

### Map files

`--map FILE` relates names that are not the same:

```text
gohard-map 1
# every signal below top is the one below tb.dut
scope top tb.dut
# one bit of a register that synthesis split
name top.q_1 tb.dut.q slice 1 downto 1
# an FSM that synthesis encoded
name top.st tb.dut.st code 001 idle code 010 run
```

`approx` after the slice marks a name that is a best effort; the report
repeats it. The traces may be in either order. Relate named nets and
registers, not cells: Yosys makes up the names of mapped cells. A trace
may hold `name` records itself, which then apply without a file.

## The netlist: `gohard synth --format trace`

It runs the synthesized design, or with `--map ice40` its netlist, with
the inputs of a simulation, and writes a trace to compare with that of
the VHDL (#75):

```sh
gohard check --sim --tb tb
gohard synth --top top --format trace \
  --stimulus .gohard/traces/tb-0.trace -o netlist.trace
gohard trace diff --mode gold --clock tb.dut.clk \
  .gohard/traces/tb-0.trace netlist.trace
```

`--tb NAME` in place of `--stimulus` simulates the testbench first. The
inputs are those of the only instance of the top; `--dut PATH` names
another, or any scope with signals named like the ports.

`gold` accepts what the VHDL did not know, such as a register without an
initial value that the FPGA starts at 0; `gate` accepts what the netlist
does not know. `sampled` accepts neither.

* The signals have the paths of the simulation and are `std_logic` or
  `std_logic_vector`. A `name` record has the codes of an enumeration, so
  that a one-hot state register is compared with the states of the VHDL.
* Each clock is a stream, and the values are those before its edges
  (falling ones if no register uses the rising edge: `--falling`). A
  signal is on the clock of the registers it comes from; one that comes
  from none, such as an input, is on the first clock. If there is no
  clock, or its edges are not at equal distances, the trace has the
  settled values at every time: compare it without `--clock`.
* The netlist has the generics of `--generic`, not those of the instance
  in the testbench.
* An input that changes in the same delta cycle as a clock edge is seen
  by the registers of the VHDL and not by those of the netlist
  ([semantics.md](semantics.md), Q4). `gohard synth` names such inputs.
  Let the testbench change its inputs after the edge.
* A trace file cut off between two lines cannot be told from a stimulus
  that goes quiet. `gohard synth` says so if nothing changes for longer
  before the end than anywhere before.
* The `src` of a process is where the cells that drive the signal are in
  the VHDL.
* Signals that the mapper took apart and arrays of anything but bits are
  not in the trace: `trace diff` lists them. An `inout` port shows only
  what the design drives.

## Replay: `gohard check --sim --replay TRACE`

It drives the inputs of a design from a trace instead of a test bench:

```sh
gohard check --sim --tb uart_rx --replay captures/field.trace
```

`--tb` names any entity of the project; without it, it is the one the
trace names. `--generic NAME=VALUE` sets its generics. The trace can be

* a run of a larger design: the signals of the only instance of the
  entity drive its ports. If it has several, choose one with a `scope`
  record in `--replay-map FILE`;
* a hardware capture, which is sampled: at each sample the inputs change,
  and the clock edge follows after `--replay-setup TIME`, by default half
  a period;
* a formal counterexample or cover witness, which also sets the initial
  values the engine chose.

The new trace is `.gohard/traces/<tb>-<seed>.replay.trace`, next to its
repro file, which records the hashes of the trace and the map:
`--repro` runs the same replay again and refuses a changed capture. Both
files must be in the project. Values that the replay drives are marked
`modeled`.

### Gaps

Nothing is guessed. When the trace has no known value for an input
(`U`, `X`, `W`, `-`, not observed, or no such signal), the run stops with
`sim/replay-gap`, which names the first one. `--replay-gap` chooses
another policy:

| Policy | Drives |
| --- | --- |
| `fail` | nothing; the default |
| `hold` | the last known value |
| `x` | `X` |
| `keep` | `U`, `X`, `W` and `-` as they are; a value that was not observed is still an error |

Traces of simulations often start with `U`: replay them with `keep`.

### More records of a map file

| Record | Meaning |
| --- | --- |
| `clock STREAM NET [falling]` | the sample clock STREAM of the trace drives NET |
| `edge SIGNAL` | SIGNAL, of a stream that is no clock, is itself a clock or a reset: it changes at the sample, other inputs after the setup time |
| `name SIGNAL NET` | drives NET, an internal one too: it is cut from its own drivers |
| `init SIGNAL NET` | sets the initial value of NET, until the design drives it |
| `only` | drives nothing but what the map names |

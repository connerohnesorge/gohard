# Inference (#77)

`internal/rtl/infer` finds the hardware shapes in the IR of a design
([rtl-ir.md](rtl-ir.md)). `synth.Elaborate` runs its passes, so every
netlist has them applied. A pass changes cells only if every output keeps
its value at every step; everything else it finds is a note, which no
tool has to read.

`gohard synth --top NAME --format report` prints the result: a line of
totals, the register bits that no output depends on, and one line per
object with its source position. The order is by path, and the text is the
same on every run.

## What is found

| Shape | Condition | Result |
| --- | --- | --- |
| synchronous reset | a constant arm at the data input of a register | the reset of the `dff` |
| clocked read | a register that alone reads a combinational read port, or a register that is the address of one | the clock, enable, reset and collision mode of the port |
| state machine | a register of an enumeration type whose next values are its literals | note `fsm`, perhaps new codes |
| multiply-accumulate | a sum or difference that alone reads a product of two signals, and loses no bit of it | cell `macc`, note `macc` |
| counter | a next value of the register is itself plus or minus a constant | note `counter` |
| shift register | a next value is the register moved by at most half its width, or registers in a chain with the same clock, enable and reset signals | note `shift` |

A registered address merges only where the read stays the same: the
memory is written at the same clock edge, the address has no asynchronous
reset, and it has no enable unless the memory is a ROM. The port then
shows a word written at the same edge (`rdw=new`). A product with a
constant is no multiplier: it is a few additions.

## State machines

The transitions come from evaluating the next value for each state with
the inputs open, so any style of code gives them. The note lists them as
`from>to`; `infer.Extract` also gives the conditions. A register that
loads another enumeration (`state <= next_state` from a port, a delayed
copy) is no state machine, nor is one that never changes. If a state has
more than 1,024 ways out, the note says `partial` and has no edges.

A synchronous reset is no transition if the signal has `rst` or `reset`
in its name (`first` and `burst` do not count); one that the synthesis
folds into the other gates of the state counts too. Any other condition that gives the register a constant,
such as `if done = '1' then state <= idle`, is a reset of the register
for mapping, and an edge here. If the condition depends on the state it
is no reset in a hover either. Such a reset does not count for the first
state, unless nothing else gives one.

A state is unreachable if no edges lead to it from the reset value and
the initial value, and a dead end if it is reachable and no edge leaves
it. `synth/unreachable-state` and `synth/dead-end-state` are hints. They
are not reported in a unit with generics, where another value may need the
state; the report lists them there. `gohard check --synth --formal` decides
more of them ([synth-checks.md](synth-checks.md)).

### Encodings

| `fsm_encoding` of the signal | Codes |
| --- | --- |
| none | those of `enum_encoding`, or else the positions in binary |
| `"none"`, `"user"` | the same |
| `"one-hot"` | one bit per literal |
| `"binary"` | the positions, whatever `enum_encoding` says |
| `"auto"` | those of `enum_encoding`, or else one-hot below 32 literals and binary from there |
| anything else | as `"auto"`, with the hint `synth/bad-encoding` |

Without an attribute nothing changes, so the register has the bits that
the type needs. `enum_encoding` is an attribute of the type: one code of
`0` and `1` for each literal, separated by blanks. If it does not fit the
type, it is ignored with the hint `synth/bad-encoding`.

A machine with new codes has a type of its own (`state_t$2`) that names
the literals, and the note has the old type as `was`. Logic that is not a
comparison or a multiplexer reads the old code from the net `NAME$code`.
For a field of a record, the register is a net of its own and an alias
with the path of the field.

## Gates

* `TestPreserve` and `FuzzPreserve` run random machines, counters,
  multipliers and memories before and after the passes and compare every
  output; `TestPreserveRandom` does it with arbitrary logic. `TestMutants`
  expects a difference for each mistake seeded into a result.
* `TestEdges` takes exactly the edges found, under their conditions.
* `testdata/synth` has a design for each shape, with code next to it that
  must not match. The simulator agrees with the result (`TestCorpus`).

## Properties

A design that is synthesized with its properties
([formal.md](formal.md)) keeps the cells of the VHDL: the passes of this
page only add their notes and findings there, so that no proof depends on
them (`TestPropertiesInferred`). `TestInferred` of
`internal/formal/prove` runs them on such designs all the same and
expects the same verdicts, in the same step. One thing may differ: a read
port that took over the register of its address starts with any value,
as a block RAM does, and not with a word of the memory. So a statement
about the output of a ROM before the first clock edge is one about the
VHDL and not about such a block RAM.

## Export and mapping

The netlists of [export.md](export.md) say which registers are state
machines, so that Yosys keeps their codes. [Technology
mapping](techmap.md) makes the same or less hardware of a design with
these shapes than without: `TestInferMapped` compares both for every
example and NEORV32, and `TestInferExport` reads the netlists back.

## Compared with Yosys

Yosys 0.72 `synth_ice40` on GHDL 6.1.0's netlist (`ghdl --synth
--out=verilog`) and on GoHard's, 2026-12-22, one-off developer runs:

| Design | Flip-flops, GHDL | Flip-flops, GoHard | Block RAMs, both |
| --- | ---: | ---: | ---: |
| `neorv32_cpu`, default generics | 753 | 753 | 4 |
| UP5K system, GPIO inputs tied off | 1,078 | 1,077 | 22 |
| UP5K system, 4 GPIO inputs | 1,086 | 1,085 | 22 |

The first two rows are the baselines of #77; the 8 flip-flops of the third
are the synchronizers of the inputs. The one flip-flop between the two
columns is the state of `bus_switch_inst`: Yosys gives its 3 states a
one-hot code in GHDL's netlist, and GoHard keeps the 2 bits that the VHDL
asks for.

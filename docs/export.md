# Netlist exports

`internal/rtl/export` writes the [RTL IR](rtl-ir.md) for other tools and
reads their netlists back (#92). Every function is pure: the same design
gives the same bytes, in whatever order it was built.

| Format | Write, read | For | Holds |
| --- | --- | --- | --- |
| RTLIL | `RTLIL`, `ReadRTLIL` | Yosys, SymbiYosys | everything below |
| Yosys JSON | `JSON`, `ReadJSON` | `read_json`; nextpnr with `Mapped` | the same; `-` becomes x |
| BLIF | `BLIF`, `ReadBLIF` | ABC, `read_blif -wideports` | single bits only |

`Options.Texts` adds `src` attributes, `Options.Root` is the trace path
of the top module, and `Options.Mapped` rejects a design that has
anything but primitives and black boxes.

## Names

`ID` is the one rule from IR names to netlist names, and `Name` its
inverse. `Names` lists every net and cell with its IR name, trace path
and netlist name, for port checks and reports.

| IR name | Netlist | |
| --- | --- | --- |
| `gen(3).q` | `\gen(3).q` | an object of the VHDL keeps its text |
| `$add$q` | `$add$q` | generated: private to Yosys |
| `u0.$add$q` | `$.u0.$add$q` | generated in an instance |
| `a b` | `\a%20b` | blanks, control and non-ASCII bytes and `% \ " # = [ ]` |

The top module is called like its entity, and other modules by their IR
name. In BLIF, bit 2 of `q` is `q[2]` (`BitName`).

## Attributes

| Attribute | On | Value |
| --- | --- | --- |
| `src` | everything | `rtl/a.vhd:3.5-3.9`, joined with a bar |
| `init` | a register's net | the power-up value |
| `fsm_encoding` = `none` | a state register, or the record it is an element of | Yosys must not encode it again. `user` would also make it extract the machine, which loses the power-up state |
| `gohard.path` | nets, cells | the trace path of the object or of its process |
| `gohard.type` | nets | the VHDL type |
| `gohard.module`, `.unit`, `.kind` | modules | the IR name, the VHDL unit, black box or primitive |
| `gohard.generic.*`, `gohard.generics` | modules | the generics and their order |
| `gohard.init_from` | registers | `declaration` or `reset` (rtl-ir.md) |
| `gohard.readN`, `gohard.writeN` | memories | the origin of a port |
| `gohard.tri` | nets | a bus with tribufs |
| `gohard.attr.*` | everything | an attribute whose name Yosys would take for its own |

An attribute of the VHDL, such as `keep`, has its own name.

Not in a netlist: the type table, aliases, notes other than state
machines, and file hashes.

## What changes on the way

`Normalize` first makes a design that every format can hold. All tribufs
of a net become one (`$pmux` for the data, `$reduce_or` for the enable);
instances that drive a common bus must be flattened first. A
don't care in a signal becomes x, as Yosys 0.72 stops when it maps one. A
read port that has to see the new data of a write port with **another clock** is an
error: no netlist cell does that.

A black box declares in RTLIL the parameters its instances give, without
which `hierarchy -check` stops. Yosys JSON has a place for them, but
`read_json` ignores it, and BLIF has none: hand such a design to Yosys as
RTLIL. nextpnr does not mind. A text parameter of a black box must be ASCII
in JSON, and in BLIF also free of quotes, backslashes and control
characters; anything else is an error.

BLIF needs `gates.Memories` and `gates.Split` (`internal/rtl/gates`):
memories become registers (up to 65,536 bits, one write clock) and
operators become gates of at most three inputs. Besides:

* x and z constants become 0.
* A register with an asynchronous reset or load is a `.subckt` of
  Yosys's gate, such as `$_DFF_PN0_`, and BLIF cannot say its power-up
  value: a comment gives it. ABC does not read those gates.
* Tribufs are `.subckt $_TBUF_`. Properties become comments.

## Checks

`CheckJSON` checks a netlist against
`internal/rtl/export/netlist.schema.json`, written from Yosys's `help
write_json`, and then ports, directions and drivers. `CheckBLIF` checks
the grammar, that models exist and fit, and that each net has one driver.
Both are pure Go and run on every export in the tests, which also pin
the examples in `internal/rtl/export/testdata`
(`go test ./internal/rtl/export -run Golden -update`).

What a netlist **does** is checked in two ways:

* In every test run, random designs are written, read back and run on the
  cycle evaluator against the original, under the
  [agreement law](semantics.md#q6-the-agreement-law).
* `go run ./tools/oracle --update rtl` runs the exports in Yosys's `sim`
  and in Icarus Verilog with Yosys's `simlib.v` and records the result in
  `testdata/rtl/oracle`. CI checks the hashes.

The law needs known clocks. A register ignores a change of its clock from
x, but a gate that chose 0 for that x sees an edge.

Things the tools do that a reader of the recordings should know (Yosys
0.72):

* `sim` cannot run `$macc_v2`, `$tribuf` or clocked read ports, and never
  returns if two write ports write one word at one edge. Yosys's own
  passes rewrite those first; the Verilog route runs the cells as they
  are.
* `sim` gives a register with an asynchronous load the value of one step
  ago, so every step is there twice.
* `simlib.v` loads such a register only at the edge of ALOAD, not while
  it is active, so that route holds the value still.
* `simlib.v`'s `$mem_v2` returns the new word on some collisions that must
  give the old one, a race in its own block, unless `SIMLIB_MEMDELAY` is
  set.
* What a latch keeps if its data changes in the instant it closes is a
  hazard, and simulators differ. The random designs avoid it.

## Equivalence

`SBY` writes a SymbiYosys file that proves with ABC's `pdr` that one
netlist refines another: where `Gold` is 0 or 1, `Gate` is the same, and
where `Gold` is x, `Gate` may be anything. Yosys's `xprop` gives the x
bits of `Gold`; unknown bits of `Gate` are free. With one clock a step is
one clock edge; with several, latches or `MultiClock` it is one instant.
Memories become registers, so it is for small ones. The script stops
unless both sides have the ports of the design and no other, by name, width
and direction, as `EQY` and `Step` do: Yosys leaves out or fits a port
that is different.

`SBY` and `Step` assume that an input of an integer or enumeration type has
only values of its type: beyond them the tools may differ, and no
simulation gets there. No design of the iCE40 slice has such an input, and
the proofs of `unbounded.txt` assume nothing about inputs. A memory written
with two clocks is no set of registers; it stays a memory until the clocks
are inputs.

Properties inside the netlists are removed first, as a false assumption
would prove anything. With one clock the script also stops if either side
has a latch or a register on another clock: SymbiYosys itself forgets
which clock a register has, and would pass it. An undriven bit of `Gold`
is x. An output that is x in `Gold` in every state proves nothing, so
every proof needs a fault that fails.

`testdata/rtl/oracle/equiv.txt` has the proofs for the examples against
`yosys -m ghdl`, each with a fault that must fail, the same with a false
assumption, one on a wrong clock, three with another port, and the other
way round. There `fsm` fails, rightly: GoHard gives the state register the
reset value at power-up and GHDL leaves it x. `ice40.txt` has the proofs
of the netlists `synth_ice40` makes. `slice.txt` has those for designs of
the iCE40 slice (#107), from `yosys -m ghdl` to the IR and from the IR to
the mapped netlist, as far as SymbiYosys ends.

`unbounded.txt` has the other proofs of the slice, also for any number of
cycles and each with a fault that is refuted (`tools/oracle/rtl_unbounded.go`,
developer-only; Yosys, its abc and z3):

| Design | GHDL to IR | IR to netlist |
| --- | --- | --- |
| `macc` | the logic between registers of the same name | one step from equal registers; five minutes of SAT for the multiplier |
| `bram` | in `slice.txt` | induction over the contents of the memory |
| system | signals that are always equal (`scorr`), around the memories | the same |

Yosys leaves out, fits or chooses many things without a word. So both sides
of these proofs, and of those in `slice.txt`, are first held to a written
list of what a design may contain (`tools/oracle/rtl_allow.go`): the cell
types, each with its pins, their widths and directions, and its parameters
with their values; the ports of the VHDL and no other; one driver for every
bit that is read; no z, and an x only where the list below gives it a
meaning; no index outside of what it chooses from, and no two selects at
once, for which Yosys may take any value; the rising edge of the one clock
everywhere; the memories with their size and ports; and the attributes that
mean nothing to a script. Anything else is refused with its name. The file
says for each pass that can choose or drop something which rule makes that
harmless. `rtl_given.go` then compares what the solver gets with the design:
ports, registers, memories, inputs and outputs of the miter. The recording
has these numbers.

A register with the other edge, a LUT that needs an open pin at 0, and for
`bram` a block RAM without a write clock are faults that the list must
refuse and the proofs, without the list, must refute. `mutants.txt` has
single changes to the real designs, of every kind that a file can have
(`rtl_mutate.go`): each is refuted, or stopped by a check, or proved equal
for a reason that is written down. In the system a fault often shows only
after a program has got to it, so random programs run on what the solver
gets before it does (`rtl_hunt.go`); that can only refute. What the solver
did not decide in 15 minutes of processor time is there as `undecided` and
is no pass. The changes that the list must refuse are in `go test`. The hash
of each proof covers what the tools read and the code of the checks, the
scripts and the commands for abc (`rtl_checks.go`), but no comment, and not
the versions of the tools, which are in the first lines of a recording.

The proofs take for granted what follows. The owner accepted all of it on
2026-12-23:

* that Yosys reads RTLIL, JSON and `cells_sim.v` rightly;
* for `macc` and `bram` that the registers start alike, which only
  simulation compares;
* for the system an asynchronous reset that is sampled at the clock
  edge, and 0 for a register without a power-up value and for every
  unknown bit, on both sides (set before a pass of Yosys can choose);
* for the system also that a memory gives what was written to it. Its
  register file, IMEM and DMEM are cut out: the proof shows that both
  sides write and read them alike, whatever they hold, and the oracle
  compares their shape and the contents of the ROM. In the netlist it
  shows too that a word read while it is written never comes from the
  block RAM;
* for the system from GHDL that GHDL writes its netlist rightly as Verilog
  and that Yosys reads that rightly. Yosys's GHDL plugin, which the others
  use, stops at this design;
* that the tools are right, and not only when they read: the passes and the
  `techmap` library of Yosys, abc, z3 and SymbiYosys, and GHDL as the
  measure of what the VHDL means. In the recording no tool checks the
  answer of another. The review did so once for what abc said of the two
  proofs of the system: an induction of its own over the same miters, with
  yices, came to the same answer. It is not in the repository;
* that the arguments in the comments of `rtl_unbounded.go` and
  `rtl_slice.go` are right: why it is enough to show for the memories what
  they show. No tool has checked those;
* that the readers of GoHard, with which the list reads a file, see in it
  what Yosys sees;
* that the device does what `cells_sim.v` says, also at power-up, where all
  registers are 0, and at a block RAM that is read and written at once;
* that nothing reads a block RAM just after configuration. For the first
  few microseconds (about 3, says
  [icotools issue 2](https://github.com/cliffordwolf/icotools/issues/2))
  an iCE40 block RAM can read as zero, whatever its contents are.
  `cells_sim.v` does not know that, so **the proofs do not cover reads in
  that time**. A design that starts from a ROM has to wait, for example
  with a counter that holds its reset;
* one clock and two values: no metastable register, no glitch in an
  asynchronous reset, no path that is too slow. GHDL drops the assertions
  of the VHDL (`--no-formal`);
* for the system, that the registers behind the reads of the memories,
  which are cut out with them, hold the same before the first read;
* the proofs end at the mapped netlist. That nextpnr gets the same one with
  other names of the ports, and all that comes after it, is only simulated.

`Step` is for designs too large for `pdr`. With every register and
memory word named on both sides (`Equiv.Cuts`), it writes one step of an
induction without any state: if the registers agree before a clock edge,
they do after it, and the outputs agree too. The state is any state, so
no wire of the miter may keep an `init`. `SBY` with the same cuts
checks the first two steps from power-up. Together they are a proof for
all time.

`testdata/synth/oracle` has a verdict for each design of the synthesis
corpus and for NEORV32, against GHDL's netlist
(`go run ./tools/oracle --update equiv`):

| Verdict | Meaning |
| --- | --- |
| `proven` | for all inputs from power-up on, by `pdr` |
| `inductive` | the same, by `Step` |
| `bounded` | no difference in the first N steps |
| `differs` | `gaps.txt` has the class (unknown values, initial values, tool bug, undefined in VHDL) and the evidence |
| `undecided` | nothing is shown; `gaps.txt` says why |
| `rejected` | GoHard reports an error; GHDL's answer is beside it |

A proof counts only beside a fault in the same design that it refutes.
`neorv32_up5k` is the SoC of the UP5K build with 1 KiB of IMEM and 64
bytes of DMEM, as each memory bit is a register here.

`EQY` writes the check for EQY, with `nomatch` rules for state registers
and `bind` for outputs that are also read inside (#94). **EQY has never
run on these files**: it is not among the tools of this project, and no
verdict above comes from it.

## iCE40

`testdata/rtl/oracle/ice40.txt` records the examples from RTLIL alone
through `synth_ice40`, `nextpnr-ice40 --seed 1 --threads 1` and
`icepack`, with equal bytes in three runs, and how many mapped cells and
nets on critical paths still have a `src` in the VHDL. For `ram` no cell
has one: Yosys's memory passes drop it.

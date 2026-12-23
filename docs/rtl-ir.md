# The RTL IR (#72)

Status: **approved by Conner on 2026-12-22**. Package
`internal/rtl` implements this text, version `gohard-rtl 1`. What the
values, clocks and resets mean next to the simulator is in
[semantics.md](semantics.md).

The IR is what GoHard's synthesis front end produces and what every
hardware tool reads: inference, exporters, technology mapping, the
formal engine and the editor.

## Decisions (#72 questions 1 to 5)

1. **Cells only, no processes.** Synthesis turns a VHDL process into
   multiplexers and registers itself, so it can report what it finds at
   the VHDL source. RTLIL's processes are never written.
2. **Types are descriptions.** A net is a flat bit vector. An optional
   type name says how to show it as VHDL:

   | VHDL | Bits |
   | --- | --- |
   | `std_ulogic`, `bit`, `boolean` | 1 |
   | enumeration | any distinct codes, listed in the type; the default is the position number in binary |
   | integer range | `IntWidth(low, high)` bits: unsigned if low >= 0, else two's complement; `0 to 1000` takes 10 |
   | array | elements side by side, the leftmost in the most significant bits |
   | record | fields side by side, the first in the most significant bits |

   Re-encoding an FSM writes another type. An alias records where a
   VHDL object went that no longer is one net.
3. **Tri-state is explicit.** A net marked `tri` is driven only by
   `tribuf` cells and `inout` connections, and an `inout` port is always
   such a net. A tri net inside the chip is legal in the IR; whether to
   warn about it is the synthesis check's decision (#97), and formal
   adds a no-conflict obligation ([semantics.md](semantics.md), Q2).
4. **Opaque units are modules without a body**, of kind `blackbox`
   (encrypted or missing source) or `primitive` (a vendor cell). The
   validator checks the ports of every instance against them. The body
   of a `simulation.models` stand-in is never synthesised; the cycle
   evaluator can be given Go models for them.
5. **Pinned to Yosys 0.72**: its RTLIL text and its internal cell
   library. A new Yosys is checked in three steps, by a developer, not in
   CI: `yosys -p 'read_rtlil X.il; check -assert'` on
   `internal/rtl/testdata/*.il`; a comparison of `help $cell+` for the
   cell types in the table below; and the exporter recordings (#94).
   The IR's own version is the first line of its text.

### Formats compared

Checked on 2026-12-21 against the current documents.

| Form | Finding | Used as |
| --- | --- | --- |
| [RTLIL](https://yosyshq.readthedocs.io/projects/yosys/en/latest/appendix/rtlil_text.html) | wires, memories, cells, processes; digits `0 1 x z m -`; a wire and a cell must not share a name | the lossless export; the cell library is the model for ours |
| Yosys JSON (`yosys -p 'help write_json'`) | ports, cells, memories, net names as bit numbers; no processes | the export after mapping, for nextpnr |
| [CIRCT seq](https://circt.llvm.org/docs/Dialects/Seq/), [comb](https://circt.llvm.org/docs/Dialects/Comb/RationaleComb/) | registers are operations with clock, enable, reset kind and value, and initial value as fields; `comb` is two-state, and division by zero is undefined | the shape of registers; not a dependency (C++) |
| [LLHD](https://circt.llvm.org/docs/Dialects/LLHD/) | processes and drives over an event queue | not used: the simulator already covers this level |
| FIRRTL | no latch and no `x`/`z` values (from #72, not checked again) | not used |
| BLIF, EDIF | bits and vendor cells only (from #72, not checked again) | BLIF is a debug export; EDIF only through Yosys |

## Design

A design has a table of source files, a table of types, modules and the
name of the top module. A module is one specialisation of an entity: one
architecture and one set of generic values.

* **Nets** have a name, a width of 1 to 2^20 and one driver: an input
  port, the output of one cell, one `assign`, or for tri nets any number
  of tribufs. A net without a driver is `x`.
* **Operands** (`Sig`) are concatenations of net slices and constants.
  There is no concat or slice cell. Widths are strict: no operand is
  extended or cut implicitly, except where the table says so.
* **An output** always drives one whole net. `assign` names a part or a
  combination of other nets and costs nothing.
* **Constants** have the digits `0 1 x z -`, most significant first.
* **Origins**: every module, net, cell and memory port has a list of
  byte spans of the VHDL source, the primary one first.
* **Attributes** are key and string pairs. They never change meaning.

## Cells

w is the width of the output y. "s" marks cells with a `signed` flag.

| Cell | Yosys | Operands and meaning |
| --- | --- | --- |
| `not` `neg` | same | a: w |
| `reduce_and` `reduce_or` `reduce_xor` | same | a: any; w = 1 |
| `and` `or` `xor` `xnor` `add` `sub` | same | a, b: w |
| `mul` s | `$mul` | a, b: any width, extended to w |
| `macc` s | `$macc_v2` | a * b + c, or with `sub` c - a * b; extended to w; one product, one addend |
| `div` s | `$div` | a, b: w; truncates, VHDL `/` |
| `mod` s | `$mod` | a, b: w; sign of a, VHDL `rem` |
| `modfloor` s | `$modfloor` | a, b: w; sign of b, VHDL `mod` |
| `shl` `shr` | same | a: w; b: unsigned amount, any width; fills with 0 |
| `sshr` | `$sshr`, `A_SIGNED` 1 | as `shr`, fills with the sign bit of a |
| `shiftx` | `$shiftx`, `B_SIGNED` 0 | y = a[b+w-1:b]; bits outside a are x |
| `eq` `ne` | same | a, b: same width; w = 1 |
| `lt` `le` `gt` `ge` s | same | a, b: same width; w = 1 |
| `mux` | `$mux` | s ? b : a |
| `pmux` | `$pmux` | a if s = 0; slice i of b if only s[i] is 1; else x |
| `bmux` | `$bmux` | slice number s of a |
| `demux` | `$demux` | a in slice number s of y, 0 elsewhere |
| `tribuf` | `$tribuf` | drives a on `bus` while s is 1 |
| `dff` | `$dff` family | see Registers |
| `latch` | `$dlatch` `$adlatch` | see Registers |
| `mem` | `$mem_v2` | see Memories |
| `inst` | the module | see Instances |
| `assert` `assume` `cover` | same | a: 1, checked while s (1 bit) is 1 |

The set is closed: a new kind changes the version line. What a VHDL
front end must know:

* A `case?` choice with `-` compares only the other bits: an `eq` on
  those bits of the operand.
* An FSM is a note (`note fsm NET`) on the state net and an enum type,
  not a cell. `$fsm` would hide the logic from every tool that works on
  bits. [inference.md](inference.md) lists the kinds of notes.
* `x` as the default of a `pmux` says "cannot happen": synthesis may use
  it, formal treats it as free.

### Registers

| Field | Text | Meaning |
| --- | --- | --- |
| Clock, ClockNeg | `clk=` or `clkn=` | rising or falling edge; `dff` only |
| D | `d=` | next value |
| En | `en=` | active high; optional on a `dff`, required on a `latch` (transparent while 1) |
| Reset, Rst, RstLow | `arst=` `srst=` `aload=`, with `n` if active low | asynchronous reset, synchronous reset, asynchronous load |
| Value | `value=` | the reset value, a constant |
| Load | `load=` | the signal `aload` loads: an asynchronous reset to something that is no constant, or both set and reset |
| EnGatesReset | `gated` | a synchronous reset acts only while En is 1 |
| Init, InitFrom | `init=` `from=` | power-up value and where it comes from |

| Fields | Yosys cell |
| --- | --- |
| none, or En | `$dff`, `$dffe` |
| async, async and En | `$adff`, `$adffe` |
| sync, sync and En, sync and En and gated | `$sdff`, `$sdffe`, `$sdffce` |
| aload, aload and En | `$aldff`, `$aldffe` |
| latch, latch and async | `$dlatch`, `$adlatch` |

`from` is one of:

* `reset`: the declaration has the value the reset also gives. The
  validator checks it, except for an asynchronous load.
* `declaration`: only the declaration gives the value. This includes the
  implicit default of a type with no metavalue: an enumeration, integer,
  `bit` or `boolean` signal starts at its leftmost value in VHDL. The
  declaration is that of the signal or port that the process assigns to.
* absent: no value; the register powers up unknown (`U`).

GHDL differs on the implicit default: it writes `init` for an explicit
default only, so an enum register without a default is free in Yosys
(measured, `q3_init` in [semantics.md](semantics.md)).

### Memories

`mem` has a depth, a word width, read ports, write ports and power-up
words. It maps to one `$mem_v2`.

* A read port without a clock is combinational. One with a clock has an
  output register with optional enable, synchronous reset (priority over
  the enable) and power-up value. That value counts as from `reset` if
  the port's reset gives the same one, else as from `declaration`.
* `rdw=` has one entry per write port for a read and write of the same
  word at the same edge: `old` (a VHDL signal array), `new` (a shared
  variable written first) or `x`. They are the transparency and
  collision masks of `$mem_v2`.
* Write enables are per bit. At one edge the later write port wins
  (all bits set in `WR_PRIORITY_MASK`). Two ports with different clocks
  that write one bit at the same instant leave x. A clock that a
  register makes from the other one is later, so it is not the same
  instant, and `rdw` does not apply: the read gives the old word and the
  later write wins.
* A read outside the depth gives x, a write outside does nothing.

### Instances

`inst` names a module, its generics (only for modules without a body),
and its connections, sorted by port. An input must be connected.
Outputs drive whole nets and may be left open.

## Names

A module, net or cell name is any non-empty string. Nets and cells of a
module share one namespace, because Yosys rejects an RTLIL module in
which a wire and a cell have the same name.

| Object | Name |
| --- | --- |
| module | `lib.entity(arch)`, plus `#` and 8 hex digits of a hash of the generics if there are any |
| net of a VHDL object | its lower-case path in the module: `gen(3).q` |
| instance, memory, property | its VHDL label or name |
| other cells | `$kind$hint`; the hint is the object it is computed for |
| their output | the cell name and `_y`; a register drives the net of the VHDL signal |
| second use of a name | `$2`, `$3`, … appended |

After `Flatten`, names have the instance path in front (`u0.q`). They
are then the trace's paths below the top.

Names come from the VHDL source and the order the builder is called in,
so a front end that walks the source in order gives the same names every
time (P1).

## Canonical text

`Encode` writes it, `Decode` reads it. One design has one text: Decode
accepts only what Encode would write, and `Encode(Decode(t)) == t`. The
golden files and `Design.Hash` use it.

```
design  = "gohard-rtl 1" { file } { type } [ top ] { module }
file    = "file" NAME [ HASH ]
type    = "type" NAME "logic" WIDTH
        | "type" NAME "bit" WIDTH
        | "type" NAME "enum" WIDTH { NAME "=" CONST }
        | "type" NAME "int" WIDTH LOW HIGH
        | "type" NAME "array" WIDTH INT ( "to" | "downto" ) INT NAME
        | "type" NAME "record" WIDTH { FIELD "=" NAME }
top     = "top" NAME
module  = "module" NAME ( "logic" | "blackbox" | "primitive" )
              LIBRARY ENTITY ARCH [ src ] { attr }
          { "generic" NAME VALUE }
          { "net" NAME WIDTH [ "tri" ] [ "type=" NAME ] [ src ] { attr } }
          { "port" ( "in" | "out" | "inout" ) NAME }
          { "assign" NAME sig }
          { "alias" PATH sig [ "type=" NAME ] [ src ] { attr } }
          { "cell" KIND NAME { FLAG | FIELD "=" value } [ src ]
                { attr } { read } { write } { word } { param } { conn } }
          { "note" KIND SUBJECT [ src ] { attr } }
          "end"
attr    = "  attr" NAME STRING
VALUE   = CONST | INT | STRING
read    = "  read" { FIELD "=" value } [ src ]
write   = "  write" { FIELD "=" value } [ src ]
word    = "  word" ADDRESS CONST
param   = "  param" NAME VALUE
conn    = "  " ( "in" | "out" | "inout" ) PORT sig
sig     = part | "{" part { "," part } "}"
part    = CONST | NAME [ "[" INT [ ":" INT ] "]" ]
CONST   = WIDTH "'" { "0" | "1" | "x" | "z" | "-" }
src     = "@" span { "|" span }
span    = FILE ":" START "-" END
```

* One record per line, fields separated by one space, a line feed after
  every line, no comments.
* Parts and digits are written most significant first.
* `FILE` is the number of the file record, counted from 1. `START` and
  `END` are byte offsets, the end exclusive.
* A NAME is bare if it is printable ASCII, does not start with a digit
  and has none of `"',{}[]=@|` or a backquote. Otherwise it is a Go
  string literal in ASCII.
* Files, types, modules, nets, assigns, aliases, cells and notes are
  sorted by name, in byte order; aliases and notes of one name by their
  text. Ports, generics and memory ports keep
  their order.
* Fields have the fixed order of `Encode`; absent fields have their
  default.

## Sources and Yosys `src`

Inside GoHard an origin is a file and a byte span. At an export it
becomes Yosys's `path:line.col-line.col`: line and column count from 1,
columns count bytes and the end is exclusive. Yosys's Verilog reader
writes the same: `a&b` at columns 14 to 16 is `2.14-2.17`. Several
origins are joined with `|`. In a path `|` is written `%7C`, `%` as
`%25` and every byte that is not printable ASCII as `%XX`.

`Design.Src` and `Design.ParseSrc` convert both ways and are inverse
(`FuzzSrc`). `SrcLoc.Techlib` marks places in Yosys's own libraries
(`/share/ice40/...`), which are not the user's source. The hierarchical
path goes in the attribute `gohard.path`, never in `src`.

## Notes for exporters

[export.md](export.md) describes the exporters.

* The example RTLIL in `internal/rtl/testdata/*.il` shows the cell
  shapes. All cell types of the table pass Yosys 0.72
  `read_rtlil; check -assert`.
* `check -assert` rejects two `$tribuf` cells on one net, also on an
  output. Merge the tribufs of a net into one: data from a `$pmux`,
  enable from the `or` of all enables.
* A power-up value is the `init` attribute of the wire the register
  drives.
* The combinational cells were compared with Yosys's `simlib.v` in
  Icarus Verilog, for all pairs of 4-bit operands over 0, 1 and x and
  both signednesses: they never contradict it. Where they differ, the IR
  knows a bit that `simlib.v` leaves x: the low bits of a sum or product
  below the first x, and a `pmux` whose choices agree.

## Examples

`internal/rtl/testdata` has a counter, an FSM and a single-port RAM as
VHDL, canonical text and RTLIL. The counter's cells:

```
cell add $add$q a=q b=4'0001 y=$add$q_y scope=p_count @1:508-513
cell dff $dff$q clk=clk d=$add$q_y en=en arstn=rst_n value=4'0000 init=4'0000 from=reset y=q scope=p_count @1:503-513
```

Recorded once with Yosys 0.72, `read_rtlil X.il; check -assert;
hierarchy -check; write_json X.json; synth_ice40; check -assert`:

| Design | Result | iCE40 cells |
| --- | --- | --- |
| counter | 0 problems | 5 `SB_LUT4`, 4 `SB_DFFER`, 2 `SB_CARRY` |
| fsm | 0 problems | 4 `SB_LUT4`, 2 `SB_DFFESR` |
| ram | 0 problems | 1 `SB_RAM40_4K`, 22 `SB_DFF`, 13 `SB_LUT4` (the read-first behaviour needs logic around the block) |

GHDL finds the same registers and the same memory in the three VHDL
files (`$adffe`; `$sdffe`; one `$mem_v2`).

## Using the package

`rtl.NewBuilder` builds, `Validate` checks, `Flatten` inlines the
hierarchy, `NewResolver` follows assigns, `Module.Order` gives the
combinational cells in topological order and `Module.Loops` the
combinational loops, by bit. `internal/rtl/cycle` runs a design cycle by
cycle. `internal/rtl/rtltest` generates random valid designs and replays
simulator traces, for tests.

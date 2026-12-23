# Bitstreams with the open FPGA tools

`gohard impl` (#84) builds a bitstream and writes one deterministic
record of the result. For the iCE40 UP5K, HX1K and HX8K GoHard makes the
netlist itself (#107) and needs only nextpnr and icepack; for other parts
GHDL and Yosys make it. It
is opt-in: no other command needs these programs, and GoHard never
downloads or bundles them.

    gohard impl --target icebreaker
    gohard impl --part ice40-up5k-sg48 --constraints board.pcf

The first form builds a target of `gohard.yaml`
([constraints.md](constraints.md)); `--target` can be left out when
there is only one. `--part`, `--chip`, `--top` and `--constraints`
replace what the target says; a new `--part` also drops its `board`,
`family` and `chipdb`. In the second form `--target NAME`, if
`gohard.yaml` has no such target, just names the folder of the results.

The programs must be on `PATH`. `nix develop .#fpga` in a checkout of
GoHard has the versions the tests were recorded with; another version
runs with the warning `impl/tool-version`.

| Family | `--part` examples | Constraints | Programs |
| --- | --- | --- | --- |
| iCE40 | `ice40-up5k-sg48`, `ice40-hx1k-tq144` | `.pcf`, `.sdc` | `nextpnr-ice40`, `icepack`; `yosys` with `--frontend ghdl` and for other parts than UP5K, HX1K and HX8K |
| ECP5 | `LFE5U-25F-6BG256C` | `.lpf`, `.sdc` | `yosys`, `nextpnr-ecp5`, `ecppack` |
| Gowin | `GW1NR-LV9QN88PC6/I5` with `--chip GW1N-9C` | `.cst`, `.sdc` | `yosys`, `nextpnr-himbaechel`, `gowin_pack` |

A part may be written in any way `gohard.yaml` takes it, such as
`iCE40UP5K-SG48`; the record has one spelling. An unknown package, or a
Gowin part number that two dies carry (`GW1N-9`, `GW2A-18`) without
`--chip`, is an error at once.

`gohard help impl` lists the flags. The seed is 1 unless `--seed` says
otherwise, and nextpnr always runs with one thread.

## Front ends

* `--frontend gohard`: GoHard's own synthesis and
  [mapping](techmap.md), those of `gohard synth --map ice40`, with
  `SB_MAC16` on the UP5K. Only for the UP5K, HX1K and HX8K; an error
  for another part. No program runs before nextpnr. `--generic` values are
  read as VHDL, so a value of a type GoHard cannot read is an error.
* `--frontend ghdl`: `ghdl --synth --out=verilog`, read by Yosys.
* `--frontend auto` (default): `gohard` for the UP5K, HX1K and HX8K,
  `ghdl` for every other part. The record says which it was (`frontend`). A
  design that GoHard cannot synthesize ends with a `synth/` error at its
  place in the VHDL. **On these parts such a design now needs
  `--frontend ghdl`**, which used to be the default; a line after the
  error says so. It is never given to GHDL without being asked, as the
  same command would then build with different tools from one edit to the
  next.
* `--frontend ghdl-plugin`: `yosys -m ghdl`. The pinned plugin
  (yosys-ghdl 2025-05-23) stops on for-generate statements, on `inout`
  ports and on NEORV32, which is why it is not the default. For a design
  it reads, the bitstream can be the same (it is for
  `testdata/fpga/blinky`).
* `--netlist FILE.il`: an RTLIL netlist, mapped by Yosys.
* `--netlist FILE.json`: a Yosys JSON netlist already mapped to the
  family's cells, which goes straight to nextpnr.

GoHard checks the VHDL first and runs no tool when it finds an error.

Both front ends give a port the same netlist name and the same order of
bits, so a constraint file works with either
([names](../testdata/fpga/README.md#port-names)). With `gohard` every net
and cell has the exact place in the VHDL and the path of its object, and
the `synth/` warnings are in the record. The netlists differ in the rest:
Yosys gives a state machine one register for each state, GoHard keeps the
encoding of [the IR](rtl-ir.md).

Limits:

* A component of the design named `SB_...` (`SB_PLL40_CORE`, `SB_HFOSC`,
  `SB_IO`) is that primitive of the iCE40: both front ends give nextpnr
  its name, ports and parameters as nextpnr writes them.
* GoHard's netlist has no global buffers, PLLs or SPRAM of its own, and
  the operand registers of `SB_MAC16` stay in logic cells.
* GHDL does not get the `--define` and `defines:` identifiers and
  rejects conditional analysis directives in the source.
* PSL and assertions are left out.
* A record port of the top may not have one-bit elements: nextpnr 0.11.1
  crashes when it writes them (`impl/rejected`).
* Yosys does not infer the SPRAM of the UP5K.

## Constraints

Before any program starts, GoHard makes the checks of
[constraints.md](constraints.md#checks) on the target's files, or on
those of `--constraints`, with the ports that `--generic` gives the top.
An error there ends the run with exit code 1, or 2 when a file or the
part of the target cannot be used. With `--allow-unconstrained` a port
without a pin is no error. For `--netlist` only the statements and the
pins are checked. nextpnr takes one pin file and one `.sdc` file.

A port without a pin is an error unless `--allow-unconstrained` is
given. nextpnr says so itself for a port missing from the file, but
places every pin silently when there is no iCE40 or ECP5 file at all;
GoHard does not let that pass (`impl/unconstrained`). nextpnr has no such
switch for Gowin.

## Results

`.gohard/impl/<target>/` holds everything; `<target>` is the name of the
target, or the part without one. A run first removes the earlier
results, so a folder with a record belongs to the build the record
describes. A second run for the same target stops at once with exit code
2 while the first one builds. A run that was killed leaves a file
`.running-*`, which the next one asks you to remove.

| File | Contents |
| --- | --- |
| `design.bin`, `.bit` or `.fs` | the bitstream |
| `record.json` | the implementation record, below; written last |
| `report.json`, `placed.json`, `netlist.json` | nextpnr's report, the placed netlist, the mapped netlist |
| `ghdl.log`, `yosys.log`, `nextpnr.log`, `pack.log` | what each program printed |

Exit codes: 0 built; 1 the design does not fit, has a constraint error
or misses its timing (`impl/rejected`, `impl/unconstrained`,
`impl/timing-failed`); 2 a program is missing, crashed or ran past
`--timeout` (`impl/tool-missing`, `impl/tool-failed`, `impl/timeout`).

## Incremental builds

    gohard impl --target icebreaker --incremental

starts place and route from the build before, in the folder of the target
(#89, iCE40 and ECP5). Synthesis always runs in full. A cell with the same
name and type goes back to its place, unless it is next to a new cell on a
small net, and the wires between two such cells are used again. A carry
chain or a shared tile goes back whole or not at all.

nextpnr has no option for this. GoHard hands it two Python programs
(`lock_place.py`, `lock_route.py`, `lock.txt`) with `--pre-place` and
`--pre-route`. They choose places and wires only, and the netlist is that
of a full build. nextpnr does not check a wire it is given, so the
programs ask it for each step whether it is free, and GoHard looks
through the routed design for a wire that goes through a used LUT or to
the wrong input of one.

The build is a full one, and `incremental.full` in the record says why,
when there is no build before or it was for another part, front end or
seed, when more than 30 % of the cells would move, when nextpnr finds
no way to place or route the rest, or when a clock ends more than 5 %
slower than in the last full build (`full_mhz` in the record). In the last
case both runs of nextpnr take their time. The result depends on the
build before, so for equal bytes build in full. Do that for a release too.

`tools/implbench` measures it with 21 one-line edits of the designs in
`testdata/fpga`, on an otherwise idle machine with 4 virtual CPUs at 2.3 GHz
(nextpnr 0.11.1, one thread, seed 1):

| | iCE40 HX8K, 55 % full, 12 edits, `--frontend ghdl` | the same with `gohard` | ECP5 25F, 42 % full, 4 edits |
| --- | --- | --- | --- |
| built from the build before | 7 | 8 | 2 |
| nextpnr then | 6.3 to 11.9 s (full: 12.5 s) | 4.7 to 9.3 s (full: 12.1 s) | 10.7 and 11.0 s (full: 45.3 s) |
| `gohard impl` then | 15 to 21 s (full: 21 to 31 s) | 8 to 12 s (full: 14 to 19 s) | 27 and 28 s (full: 69 and 70 s) |
| fmax lost against a full build | -1.2 to 4.4 % | -7.6 to 2.8 % | -1.7 and 0.5 % |

* All 21 iCE40 bitstreams did what the simulator says for at least 5000
  cycles, and nextpnr gave the same bytes when run again.
* **Nothing has checked that an incremental ECP5 bitstream works.** No
  decoder reads it; only the placed netlist, which does not show a wrong
  wire, was compared with that of a full build. `gohard impl` says so in
  its last line.
* **With `--frontend gohard` three of the 12 edits were built in full as
  they came out slower**: other seeds of the lanes (57 MHz after 76), one
  more lane (64) and a wider counter (71). The kept lanes leave only
  scattered holes, so a new lane is spread over the whole device, and
  registers of another type end up some eight rows from the carry chains
  they feed. Such a build takes longer than a full one: 20 to 23 s instead
  of 15 to 18 s. The rule compares with the last full build of the design
  before the edit, so a loss that the edit itself causes also leads to a
  full build.
* The other edits changed too much and were built in full. Subtracting in
  each lane, for one, renames 559 of 4737 cells, and with their neighbours
  that is more than 30 %.
* The goal of #89, at most 6 s for nextpnr, is missed by most of these
  edits. Its goal of 25 s from the edit to the timing holds with
  `--frontend gohard` for all 21, and with `ghdl` unless a large design is
  built in full, which takes up to 31 s.
* A design of a few hundred cells is built faster in full: loading the
  names of the wires alone takes seconds on a UP5K or HX8K.

## The implementation record

`record.json` is the only interface to a build: editor features read it
and never a tool's own files. Equal inputs, tools and seed give equal
bytes. It has no time, host or absolute path. `schema` is 1 and changes
when a field goes away or changes its meaning; new fields do not change
it. The Go type is `impl.Record`.

| Field | Meaning |
| --- | --- |
| `schema`, `gohard` | record version; the GoHard version that wrote it |
| `target`, `top`, `generics` | name of the target in `gohard.yaml` (or of the folder), top entity, `NAME=VALUE` overrides |
| `part` | `name`, `family` (`ice40`, `ecp5`, `gowin`), `device`, `package`, and `speed` and `chip` where they apply |
| `frontend`, `seed`, `threads` | how it was built |
| `inputs` | `path`, `role` (such as `vhdl`, `constraints`, `config` for `gohard.yaml`), `library`, `sha256` of each input (of an empty file if there is no `gohard.yaml`); the record is stale when one differs |
| `tools`, `commands` | name and reported version of each program; each command line |
| `incremental` | with `--incremental` only: `base` (the `placed_sha256` of the build before), `cells_kept` of `cells`, `arcs_kept` of `arcs`, or `full`, why nothing was kept |
| `bitstream` | `path` in this folder, `size`, `sha256` |
| `netlist_sha256`, `report_sha256`, `placed_sha256` | hashes of the normalized files |
| `placement_sha256` | hash of only where each cell was placed |
| `ports` | `name`, `direction`, `width` as the constraint file names them |
| `cells` | `type` and `count` of the mapped cells |
| `utilization` | `bel`, `used`, `available` per device resource |
| `clocks` | `net`, `signal` (the VHDL name, or empty), `achieved_mhz`, `constraint_mhz` (nextpnr's 12 MHz when nothing sets it), `met`; `full_mhz`, the rate in the last full build, if this one kept cells |
| `critical_paths` | `from` and `to` (clock edges), `delay_ns`, `hops`; `clock`, `required_ns` and `slack_ns` when one constrained clock launches and captures the path; `start` and `end`, its registers |
| `late_registers` | the registers that get their data too late, the worst first: a register, `clock`, `bits` (how many are late), `slack_ns` |
| `instances` | `path`, `entity` and the `cells` in and below each instance; `partial` when cells of the netlist do not name their instance |
| `signals` | each signal that is still a net: its path, `span` (the declaration), `fanout` of the widest bit, and `slack_ns` of a register |
| `diagnostics` | what GoHard's synthesis said about the design: `code`, `severity`, `message` and `span`; only with `gohard`, and only if there is something |

This is the list of critical paths for other programs too: a register has
`cell`, `net`, `signal` (the hierarchical path of the VHDL signal below
the top, or empty) and `spans`. The slack of `late_registers` and
`signals` leaves out the setup time of the register, which nextpnr
reports for the critical paths only.
[Editors](editors.md#place-and-route) show all of it on the VHDL.

A hop has `type` (`clk-to-q`, `source`, `routing`, `logic`, `setup`),
`delay_ns`, `from` and `to` (`cell`, `port`, `x`, `y`), the `net` of a
routing hop, `signal` (the VHDL signal that is named after) and `spans`: the VHDL places it comes from (`path`,
one-based `line` and `column`, and an exclusive end when the tool gives
one). `approximate` marks spans found by matching a net name to a
signal, because the tools gave no source location. `object` is the path
below the top of the signal or process a net or cell was made for
(`u1.count`); only the `gohard` front end knows it.

Normalized means: the install folder of Yosys, its version banner and
nextpnr's thread count are taken out. The files on disk are unchanged.

## Reports of other tools

GoHard starts no vendor tool, but it reads what your own build with one
left behind (#90):

    gohard impl --reports output_files/top.sta.rpt \
        --reports output_files/top.fit.rpt
    gohard impl --reports impl/pnr/top_tr_content.html \
        --reports impl/pnr/top.rpt.html

This runs nothing and changes no file of the tool. It reads the VHDL for
the names in the reports and writes a record to `.gohard/impl/quartus/`
or `.gohard/impl/gowin/`, or the folder `--target` names, which
[editors](editors.md#place-and-route) show like that of a build. Do it
again after each build. `--top` names the top entity when there are
several; the options that steer a build are refused.

| Tool | File | What is read |
| --- | --- | --- |
| Quartus Prime | `NAME.sta.rpt` | clocks, the lowest fmax of all delay models, setup paths |
| | a `.rpt` file from `report_timing -setup -detail full_path` | the steps of those paths |
| | `NAME.fit.rpt` | use of the device; LUTs, registers, block RAMs and DSP blocks of each instance |
| Gowin EDA | `NAME_tr_content.html` | fmax of each clock, setup paths and their steps |
| | `NAME.rpt.html` | use of the device |

Compared with the record of a build:

* **The readers were never tried on files of the real tools.** They were
  written from public documentation (Gowin SUG940 and SUG100, the
  Quartus handbook, published example reports) and are tested with
  synthetic reports in `testdata/reports`. A report they cannot make
  sense of is an error; a table they do not find is left out. Please
  report either.
* Reports for two devices, or a Quartus fitter report of another top, are
  refused. A number with a decimal comma is not read.
* Every VHDL place is `approximate`. The reports give the names of cells,
  not of source lines; a register is matched to the signal it is named
  after. LUTs with invented names have no place.
* `late_registers` has only what is in the report: Quartus and Gowin list
  a limited number of paths. Slacks include the setup time.
* `signals`, `ports`, `commands`, `bitstream` and the hashes are empty.
  An input of role `report` is a file that was read.
* A source written after the reports has an empty `sha256`, and the
  record is shown as stale. A source that was edited while the tool ran
  is not noticed.

Vivado, Radiant, Diamond and Libero reports are not read.

## Does the design run?

`tools/icesim` answers for iCE40 without a board. It decodes the
bitstream (`iceunpack`, `icebox_vlog`), completes the model and compares
it in Icarus Verilog with a file of inputs and expected outputs:

    go run ./tools/icesim -part ice40-up5k-sg48 -pcf up5k.pcf \
        -top tally -vectors tally.vec design.bin

A testbench can write that file from GoHard's simulator;
`testdata/fpga/tally/tally_tb.vhd` does, and package
`tools/icesim/icebox` documents the format. A line `run` in it starts
again with a chip that was just configured. `-uart PORT:CLOCKS` prints
the characters the bitstream sends, and `-faults N` inverts one LUT or
block RAM or clears one bit of a DSP block at a time and lists the faults
that the vectors do not notice.

What the decoder models:

* Logic, carry, flip-flops and `SB_RAM40_4K` with initial contents:
  right as `icebox_vlog` prints them. All four data widths were checked
  against real bitstreams.
* `SB_MAC16`: `icebox_vlog` leaves the block out, so its outputs have no
  driver. icesim adds it from the bitstream's configuration bits. The
  multiply-add, accumulator, two 8x8, pipelined and add/subtract modes
  were checked. Two cascaded blocks are refused.
* An asynchronous reset that is active from the start: `icebox_vlog`
  looks only at its edge, so icesim adds the start.
* SPRAM, PLLs, oscillators and the hard IP are refused, never read as X.

The vectors must name every output of the design and compare each one in
at least one cycle; otherwise icesim gives no verdict (exit 2).

The model has no delays: timing is nextpnr's answer, in `clocks`.

## Recordings

The tests run no tool. `tools/oracle` records the builds of
`testdata/fpga` (sections `impl`, `bitstream`, `ports`, `constraints`,
`icesim`, `fmax`, #88, #107) and the tests replay them. To move a tool version, change
the `nixpkgs-fpga` pin in `flake.nix` and `impl.Pinned`, then in
`nix develop .#fpga` run

    go run ./tools/oracle --update impl bitstream ports constraints \
        icesim fmax

and commit the pin and the recordings together, so the diff shows what
the new versions change.

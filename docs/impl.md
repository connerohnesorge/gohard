# Bitstreams with the open FPGA tools

`gohard impl` (#84) builds a bitstream and writes one deterministic
record of the result. For the iCE40 UP5K and HX1K GoHard makes the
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
| iCE40 | `ice40-up5k-sg48`, `ice40-hx1k-tq144` | `.pcf`, `.sdc` | `nextpnr-ice40`, `icepack`; `yosys` with `--frontend ghdl` and for other parts than UP5K and HX1K |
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
  `SB_MAC16` on the UP5K. Only for the UP5K and the HX1K; an error for
  another part. No program runs before nextpnr. `--generic` values are
  read as VHDL, so a value of a type GoHard cannot read is an error.
* `--frontend ghdl`: `ghdl --synth --out=verilog`, read by Yosys.
* `--frontend auto` (default): `gohard` for the UP5K and the HX1K, `ghdl`
  for every other part. The record says which it was (`frontend`). A
  design that GoHard cannot synthesize ends with a `synth/` error at its
  place in the VHDL; it is never given to GHDL without being asked, as
  the same command would then build with different tools from one edit to
  the next.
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
target, or the part without one. A run first removes the earlier results, so a folder with a
record belongs to the build the record describes.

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
| `inputs` | `path`, `role` (such as `vhdl`, `constraints`), `library`, `sha256` of each input; the record is stale when one differs |
| `tools`, `commands` | name and reported version of each program; each command line |
| `bitstream` | `path` in this folder, `size`, `sha256` |
| `netlist_sha256`, `report_sha256`, `placed_sha256` | hashes of the normalized files |
| `placement_sha256` | hash of only where each cell was placed |
| `ports` | `name`, `direction`, `width` as the constraint file names them |
| `cells` | `type` and `count` of the mapped cells |
| `utilization` | `bel`, `used`, `available` per device resource |
| `clocks` | `net`, `signal` (the VHDL name, or empty), `achieved_mhz`, `constraint_mhz` (nextpnr's 12 MHz when nothing sets it), `met` |
| `critical_paths` | `from`, `to`, `delay_ns` and `hops` |
| `diagnostics` | what GoHard's synthesis said about the design: `code`, `severity`, `message` and `span`; only with `gohard`, and only if there is something |

A hop has `type` (`clk-to-q`, `source`, `routing`, `logic`, `setup`),
`delay_ns`, `from` and `to` (`cell`, `port`, `x`, `y`), the `net` of a
routing hop, and `spans`: the VHDL places it comes from (`path`,
one-based `line` and `column`, and an exclusive end when the tool gives
one). `approximate` marks spans found by matching a net name to a
signal, because the tools gave no source location. `object` is the path
below the top of the signal or process a net or cell was made for
(`u1.count`); only the `gohard` front end knows it.

Normalized means: the install folder of Yosys, its version banner and
nextpnr's thread count are taken out. The files on disk are unchanged.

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

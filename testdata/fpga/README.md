# FPGA reference designs

The designs that `tools/oracle` builds with the open FPGA tools (#84,
#88). The `fpga` list of `testdata/corpus/corpus.yaml` names their files,
parts and hashes; `golden/` holds what the tools of `nix develop .#fpga`
said. No test runs a tool.

| Design | Shows |
| --- | --- |
| `blinky` | the smallest design, on all four parts |
| `tally` | corpus style: package, enum, records, for-generate, two entities; `cases/` holds valid and broken constraint files |
| `rom` | block RAM with initial contents |
| `mac` | a DSP block of the UP5K, registers included |
| `slow` | a path that misses its clock on purpose, with the netlists of GoHard, GHDL and the GHDL plugin (#87) |
| `lanes` | a design that fills half a device, for `tools/implbench`; it has no recordings (#89) |
| `ports` | one port of each type class, for the `ports` section |
| `blinky_fsm`, `bram`, `carry`, `macc` | the slice of #107, built by GoHard's own synthesis: a state machine with a counter, a block RAM, a carry chain, a multiply-accumulate |
| `neorv32` | the system of #107: `neorv32_top` with 8 KiB each of IMEM and DMEM, 4 GPIO and UART0; `boot.S` is its program, `image.sh` makes the image of it |

The testbenches `<name>_tb.vhd` write the vectors that the decoded iCE40
bitstreams must match (`tools/icesim`).

The recorded netlists in `golden/*.replay.gz` list the cell library of
Yosys, Copyright (C) 2012 Claire Xenia Wolf <claire@yosyshq.com>:

> Permission to use, copy, modify, and/or distribute this software for
> any purpose with or without fee is hereby granted, provided that the
> above copyright notice and this permission notice appear in all copies.
>
> THE SOFTWARE IS PROVIDED "AS IS" AND THE AUTHOR DISCLAIMS ALL
> WARRANTIES WITH REGARD TO THIS SOFTWARE INCLUDING ALL IMPLIED
> WARRANTIES OF MERCHANTABILITY AND FITNESS. IN NO EVENT SHALL THE AUTHOR
> BE LIABLE FOR ANY SPECIAL, DIRECT, INDIRECT, OR CONSEQUENTIAL DAMAGES
> OR ANY DAMAGES WHATSOEVER RESULTING FROM LOSS OF USE, DATA OR PROFITS,
> WHETHER IN AN ACTION OF CONTRACT, NEGLIGENCE OR OTHER TORTIOUS ACTION,
> ARISING OUT OF OR IN CONNECTION WITH THE USE OR PERFORMANCE OF THIS
> SOFTWARE.

## What the recordings answer (#88)

Tool versions: GHDL 6.1.0, Yosys 0.72, nextpnr 0.11.1.

**Which corpus designs synthesize.** Of the 24 designs, 14 pass `ghdl
--synth --no-formal --out=verilog` and `synth_ice40`: assert_fail,
budget_hang, case_generate, force_ext, hier_generate, md_resolve,
overload_ops, psl_comments, psl_halt, psl_named, psl_simple, psl_vunit,
textio_env, wait_forms. That says the tools accept them, not that they
make useful hardware. The GHDL plugin of Yosys takes 5 of the 14. The
others use protected types, access types, signal attributes, force,
conditional analysis or encrypted sources, or need a latch, or
(delayed_attrs) have no entity but the testbench.

**Determinism.** Every build runs twice when it is recorded and must give
the same bytes. With a fixed seed and one thread it always did, for all
three families.

**Tolerances.** Fmax depends on the seed. Over seeds 1 to 10, `tally`
reaches 69.7 to 79.0 MHz on the UP5K and 178.9 to 218.9 MHz on the HX1K,
a spread of 13 % and 22 %. An estimate made before placement cannot be
held to less than that. Cell counts do not depend on the seed. The
tolerances themselves belong to the resource estimator (#99).

**Refresh.** One commit moves the pin and the recordings; see
[docs/impl.md](../../docs/impl.md#recordings).

## Constraint files

`tally/golden/constraints.txt` has nextpnr's verdict for each case. What
it lets through matters most for GoHard's own checks (#82):

* iCE40: a port the design does not have, a frequency for an unknown net
  and extra words are only warnings. An unknown flag is ignored with a
  warning, but its value is then read as the port name. The same pin
  twice, or the same port twice, is rejected. Names are case-sensitive
  and use `hit[0]`, never `hit(0)`. A bad `set_frequency` value crashes
  nextpnr.
* ECP5: an unknown component, an unknown command, a bad `IO_TYPE` and a
  port placed twice pass without a word. Lower-case keywords are ignored,
  quotes are optional. A missing semicolon is rejected.
* Gowin: an unknown port, an unknown command, a bad `IO_TYPE` and a port
  placed twice pass. Quotes and semicolon are required: a line without
  them is ignored with a warning. A port without a pin is always
  rejected.
* All three reject an unknown pin and, unless told otherwise, a port
  without a pin.
* iCE40 and ECP5 place every pin silently when there is no file at all.

## Port names

Constraint files use the names of the netlist, as `ports.txt` records
them:

* a scalar keeps its name, with the case of the declaration;
* a vector of n bits is `name[n-1]` (the leftmost element) to `name[0]`,
  whatever its VHDL range: bit 1 of `(4 downto 1)` is `name[0]`;
* a vector of one element is a scalar, without an index;
* a record is one port per element, `rec[field]`, nested `rec[a][b]`;
* an array of arrays or records is one flat vector;
* an enumeration has ceil(log2 n) bits, an integer the bits of its range.

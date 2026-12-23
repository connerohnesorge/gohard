# Technology mapping

`internal/techmap` maps the [RTL IR](rtl-ir.md) to iCE40 primitives, for
the UP5K, HX1K and HX8K (#99). Nothing but Go is needed; Yosys is only what
the results are compared with. `Map` is a pure function: the same design
gives the same bytes, whatever the order of its cells.

Wherever the design gives 0, 1 or z, the netlist gives the same
([semantics.md](semantics.md), Q6), but for the cases named below.

```sh
gohard synth --top soc --map ice40 --format json -o soc.json
nextpnr-ice40 --up5k --package sg48 --json soc.json --asc soc.asc
```

`--device hx1k` or `hx8k` chooses another part and `--dsp` allows
`SB_MAC16`. The counts, the estimate and the memories that got no block
are on standard error.

The language server shows the counts as estimates in its lenses
([editors.md](editors.md#synthesis)); it maps in steps (`Start`, `Step`).

## Passes

1. **Pads.** A tri-state port gets an `SB_IO` per bit, and so does an
   output that can float; the netlist has it as an inout port. A bus
   inside the chip becomes and-or logic.
2. **Memories** become `SB_RAM40_4K` with contents. A memory with at most
   64 bits per block it needs, or a ROM of at most 1024 bits, becomes
   registers or LUTs, as with `synth_ice40`; `Report.Memories` says why.
   There a read port that shows new words keeps its address instead of
   its data if that has fewer bits, unless another port reads that word.
   A larger one that cannot use a block (mostly because a read port has
   no register) does too, with the warning `synth/memory-as-logic`; with
   more bits than the device has registers it is an error.
   The data sheet promises nothing if a read meets a write of the same
   word, so a port that must see the old word gets its writes one edge
   later and a bypass. That works only for ports with the clock of the
   writes. **With two clocks, a word that is read in the same instant as it
   is written is undefined**, although the simulator gives the old one.
3. **Multiplications** use `SB_MAC16` with `Options.DSP` (UP5K only): one
   for up to 16 by 16 bits, several for more, while there are blocks. A
   register that adds up the products goes into the block, with its enable
   and clear, unless it has an initial value: nothing says what the
   register of a block holds at power-up. Without a block, a
   multiply-add is the multiplier and an adder.
4. **Logic** becomes a graph of and gates and carries. Adders of three
   bits or more use `SB_CARRY`.
5. **Registers** get enables and synchronous resets where the logic in
   front of them has the form of one. `SB_DFF*` start at 0, so one that
   starts at 1 holds the inverse. An asynchronous load takes two registers
   and a latch; a latch is a LUT that reads itself.
   It cannot start at a given value: that is the warning
   `synth/init-ignored`.
6. **Rewriting** replaces cones of four inputs by smaller ones, five
   rounds. A node on the longest path may cost up to three nodes more if
   it comes earlier, but not one that reads a carry: that is mostly a sum,
   which shares the logic cell of the next carry only in one piece.
7. **Covering** chooses four-input cuts for the shortest delay, then for
   area wherever there is time left. The LUT of a sum shares the logic
   cell of its `SB_CARRY`.
8. **Late enables.** If the longest path of the cover ends at a clock
   enable, the registers with it choose between the old and the new value
   in the logic of their data instead, and passes 6 and 7 run again. That
   saves the LUT of the enable behind the condition. The new netlist is
   taken only if the estimate is faster and it has no more LUTs and logic
   cells; at most eight are tried.

Ties go to the first in an order that depends on names only. Work is
bounded by the size of the graph (`Options.Limit`), never by time.

Global buffers are left to nextpnr. SPRAM, PLLs, registers inside pads and
the operand registers of `SB_MAC16` are not used.

A memory with write clocks of two kinds is an error, as is a combinational
loop. Circuits with a race in themselves can settle differently in the
netlist: a clock gated by a register of the same clock, a register that
loads its own output without a clock, or an asynchronous load whose data
and control change at once with a latch in the design. An output that
copies a pad nobody drives is unknown.

## Sources

Every cell has the `src` of the cells it was made of, and of the net if
it only inverts it; `gohard.path` is the path of the first. nextpnr adds a
net of its own where a carry leaves a chain in the middle; that one has
no source.

## Estimate

`Estimate` finds the longest path between clocked cells of any netlist of
these primitives. The delays of the cells are those of the IceStorm
database (`tools/icetiming` writes `ice40/delays.txt`, with a hash).
**Routing is not known**: `Timing.Wire` is a guess, the local
and the input multiplexer plus half a span of general routing for every
doubling of the loads, and `Timing.Routed` is always false.

Is that better than counting LUTs? Compared with the arrival times of all
nets behind a LUT in `nextpnr-ice40 --detailed-timing-report` (UP5K, one
seed; the netlists of the CPU were of an earlier build of `gohard synth`):

| Netlist | Nets | Rank correlation: LUTs | cells only | cells and wires | Worst 100 nets found: LUTs | cells only | cells and wires |
| --- | --- | --- | --- | --- | --- | --- | --- |
| CPU, GoHard | 605 | 0.920 | 0.939 | 0.935 | 85 | 87 | 91 |
| CPU, Yosys | 700 | 0.918 | 0.978 | 0.970 | 72 | 97 | 96 |
| system, GoHard | 765 | 0.926 | 0.927 | 0.930 | 45 | 75 | 75 |
| system, Yosys | 832 | 0.921 | 0.958 | 0.964 | 47 | 84 | 81 |

So yes, but the gain comes from the delays of the cells. The loads hardly
change the order; they stay because they make the period right:

| Netlist | Estimate | nextpnr, seeds 1 to 3 |
| --- | --- | --- |
| CPU, Yosys | 29.3 MHz | 29.8, 29.6, 29.4 |
| CPU, GoHard | 27.7 MHz | 29.2, 28.2, 29.2 |
| system, GoHard | 27.7 MHz | 27.9, 27.2, 27.7 |
| system, Yosys | 25.6 MHz | 27.2, 26.7, 26.7 |

## Results

Yosys 0.72 `synth_ice40` and GoHard on the same RTLIL. The CPU is
`neorv32_cpu` with its defaults, between shift registers for nextpnr, as
its ports have 814 bits; the system is `neorv32_top` with 8 KiB each of
IMEM and DMEM, 4 GPIO and UART0 (#107). The median is over the seeds 1 to
5.

| Design | | LUT4 | Registers | Carries | RAMs | Depth | MHz (median) | Time |
| --- | --- | --- | --- | --- | --- | --- | --- | --- |
| CPU | Yosys | 1718 | 753 | 165 | 4 | 9 | 27.7 | 4.8 s |
| | GoHard | 1667 | 753 | 163 | 4 | 9 | 29.1 | 0.5 s |
| system | Yosys | 1999 | 1085 | 198 | 22 | 10 | 26.7 | 6.4 s |
| | GoHard | 2044 | 1085 | 196 | 22 | 8 | 27.7 | 1.9 s |

Netlists of other tools do less well (measured before pass 8). GHDL's
Verilog of the same designs, after `proc; opt -full; memory`, and Yosys on the same input:

| Design | Yosys LUT4 | GoHard LUT4 | |
| --- | --- | --- | --- |
| CPU | 1585 | 1844 | +16 % |
| system, 44 RAMs | 2316 | 2689 | +16 % |

Registers and RAMs are equal. Without `opt -full` it is 1633 against 1939
for the CPU, and the system takes 76 RAMs instead of 44: memories are
mapped before equal logic is merged.

The designs of the iCE40 slice (#107), from VHDL: `gohard impl` with its
own front end against GHDL and Yosys, the same constraint file, the median
of the seeds 1 to 15 (the system: 1 to 5). `golden/fmax.txt` of each folder
of `testdata/fpga` has the numbers.

| Design | Part | LUT4 | Registers | MHz (median) | Ratio |
| --- | --- | --- | --- | --- | --- |
| `blinky_fsm` | UP5K | 9 / 11 | 6 / 7 | 142.5 / 132.9 | 1.07 |
| | HX1K | 9 / 11 | 6 / 7 | 310.2 / 317.7 | 0.98 |
| `bram` | UP5K | 14 / 19 | 27 / 27 | 104.4 / 99.4 | 1.05 |
| | HX1K | 14 / 20 | 27 / 27 | 300.1 / 286.9 | 1.05 |
| `carry` | UP5K | 44 / 42 | 35 / 35 | 70.5 / 70.5 | 1.00 |
| | HX1K | 44 / 42 | 35 / 35 | 185.3 / 189.5 | 0.98 |
| `macc` | UP5K | 1 / 19 | 36 / 38 | 125.2 / 92.5 | 1.35 |
| system | UP5K | 2044 / 1950 | 1085 / 1086 | 27.7 / 27.3 | 1.01 |

`testdata/fpga/lanes`, 27 multipliers written as conditional additions,
on the HX8K: 4285 logic cells and 73.8 MHz with GoHard's front end, 4282
and 74.3 MHz with `synth_ice40` on the same IR (median of 5 seeds).
Paying for earlier sums (pass 6) had cost it 25 % more cells and a fifth
of the clock rate.

The registers of `blinky_fsm` and the system differ as Yosys changes the
encoding of a state machine to one register for each state, which GoHard
does not: in the system that of `bus_switch_inst`, three registers for
two. The `bram` of
`internal/techmap/testdata` is a placement case: it has the same cells and
as many LUTs in its longest path as with Yosys, and on the HX1K 274 against
294 MHz (median of 15 seeds; 0.93).

The gates differ from the text of #107 in three points, which the owner
accepted on 2026-12-22:

* Registers: "as many as with GHDL and Yosys" may be "no more than". No
  design above has more; the oracle fails if one does.
* Proofs: SymbiYosys, Yosys's equivalence passes, abc and z3 may take the
  place of EQY ([export.md](export.md#equivalence)).
  **The gate for equivalence is met**, under the assumptions in
  [export.md](export.md#equivalence), which the owner accepted on
  2026-12-23. They leave out reads of a block RAM in the first few
  microseconds after configuration.

  Four reviews in turn looked at the proofs of `macc`, `bram` and the
  system, and the first three found gaps. The third found that a port
  could have another direction, that a z in a parameter, a pin of another
  width or an assumption in a netlist could pass, and that Yosys gave
  registers of the system without a power-up value one other than 0. All
  of them were of one kind, so both sides of every proof are now held to a
  list of what a design may contain, and the list is tested with changed
  designs. The fourth review, by someone who did not write it, closed five
  holes in the list, none of them in these designs, and found no wrong
  proof.
* Clock rate: the median over the recorded seeds counts.

`testdata/rtl/oracle/techmap.txt` has the small designs, each placed three
times with equal bitstreams, with SymbiYosys proofs against
`cells_sim.v` and a faulty netlist that must fail. `cells.txt` compares
the models of the cells in `techmap/ice40` with the same file.

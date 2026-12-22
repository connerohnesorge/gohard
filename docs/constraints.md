# Constraint files

GoHard reads the pin, I/O and clock constraint files of an FPGA project
and checks them against the ports of the VHDL top entity and the pins of
the part, before synthesis runs (#81, #82, #83). It starts no vendor
tool. `gohard check` and the language server report the same findings.

```yaml
targets:
  icebreaker:
    top: blinky
    board: icebreaker            # or part: iCE40UP5K-SG48
    constraints: [pins/icebreaker.pcf, pins/clocks.sdc]
  tang:
    top: blinky
    part: GW1NR-LV9QN88PC6/I5
    family: GW1N-9C              # this part number exists on two dies
    chipdb: /opt/apycula/GW1N-9C.msgpack.xz   # optional: Gowin's pins
    constraints: [pins/tang.cst]
```

[config.md](config.md) describes the keys. `gohard import` writes a
target from a Quartus `.qsf` or a Vivado `.xpr`.

## Checks

| Code | Reports | Severity |
| --- | --- | --- |
| `constraint/syntax` | a statement the flow's tool stops at | error |
| `constraint/ignored` | a statement the tool skips or reads as something else | warning; hint for Tcl GoHard does not read |
| `constraint/unknown-port` | a name that is no port, with the port it resembles | warning; hint with PCF's `-nowarn` |
| `constraint/port-case` | a port in another letter case, or `x[0]` on a scalar | error; warning when the port is also placed under its own name |
| `constraint/index-out-of-range` | a bit the vector does not have, or a vector without an index | warning |
| `constraint/unconstrained-port` | a port or bit without a pin; not checked while a file of the target cannot be read | error; warning when the target has no file of the family's own format |
| `constraint/duplicate-pin` | two ports on one pin | error |
| `constraint/duplicate-port` | a port placed twice | error in PCF; warning in the other formats, where the last one wins |
| `constraint/unknown-pin` | a pin the package does not have as user I/O | error |
| `constraint/bad-io-standard` | an I/O attribute value the family does not have | error |
| `constraint/clock-not-clock` | a clock constraint on a port that no process uses as a clock | warning |
| `constraint/unknown-part`, `unknown-top`, `unreadable` | a target of `gohard.yaml` that names a missing part, board, entity or file | error |

The severities follow nextpnr 0.11.1. All three families refuse a port
without a pin, also an unused input and a constant output. A misspelled
name is only a warning there, because the port it meant is then the
error. `tools/constraintoracle` recorded what yosys, nextpnr and the
bitstream packers do with 143 small files
(`internal/target/testdata/nextpnr/`), and `TestNextpnr` holds GoHard to
the same verdict on each. The exceptions are in that test: a pin that a
Gowin package lacks is found only with `chipdb`. An `IO_TYPE`, drive or
pull value that nextpnr passes on is an error, since the packer then
fails.

`clock-not-clock` is careful: a port that reaches an instance, a
subprogram, `clk'event` or another signal may be a clock there, and gets
no warning.

`gohard impl` makes the same checks before it starts a tool; see
[impl.md](impl.md). `TestTallyConstraints` compares them with what
nextpnr said about the 51 files of `testdata/fpga/tally/cases`.

## In the editor

Hover on a port shows its constraints, and on a pin what the board wires
to it. Go to definition leads from a constraint to the port, and from
the port's declaration to its constraints. References and rename cover
both sides. Completion offers ports, pins, attributes and their values,
and a misspelled port has a quick fix. The server reads constraint files
below the project root only; `gohard check` reads any.

## The model

`internal/constraint` maps every format to one list of constraints:

| Field | Meaning |
| --- | --- |
| `Kind` | `Location` (a port on pins), `IO` (buffer attributes), `Clock`, `Timing` (another SDC command that names a port) |
| `Port` | the name as written, and its place |
| `Net`, `Pattern`, `Quiet`, `Dropped` | the name may be an internal net; it holds `*` or `?`; `-nowarn`; the tool skips the statement |
| `Pins` | the package pins as written |
| `Attrs` | I/O attributes as `NAME=VALUE`, in the format's own words |
| `MHz`, `ClockName` | a clock's frequency and its SDC name |
| `Span` | the whole statement |

A `File` also holds `Items`, which cover every byte in order, so writing
a file back gives the same text, and `Problems`. An edit such as a rename
replaces one span and leaves the rest alone.

| Format | Location | IO | Clock | Passed through unread |
| --- | --- | --- | --- | --- |
| PCF | `set_io [-nowarn] [-pullup yes\|no] [-pullup_resistor R] PORT PIN` | its options | `set_frequency NET MHZ` | nothing: nextpnr refuses the rest |
| LPF | `LOCATE COMP "P" SITE "S";` | `IOBUF PORT "P" A=V ...;` | `FREQUENCY PORT\|NET "P" N MHZ;` | `SYSCONFIG`, `BLOCK`, other statements |
| CST | `IO_LOC "P" N[,M];` | `IO_PORT "P" A=V ...;` | `CLOCK_LOC` names a net | `INS_LOC` and others, which nextpnr skips |
| QSF | `set_location_assignment PIN_X -to P` | `set_instance_assignment -name A V -to P` | in the SDC file | other `set_*` assignments |
| XDC | `set_property PACKAGE_PIN X [get_ports P]`, `-dict` | the other port properties | `create_clock` | other Tcl |
| PDC | `ldc_set_location -site`, `set_io` | `ldc_set_port -iobuf`, options of `set_io` | `create_clock` | `ldc_set_vcc`, `set_iobank`, other Tcl |
| SDC | | | `create_clock -period T [get_ports P]` | other Tcl |

The model covers pins, I/O and clocks one to one. I/O attributes keep
the vendor's names: `IO_TYPE=LVCMOS33`, `IOSTANDARD LVCMOS33` and
`"3.3-V LVTTL"` do not mean the same thing in every tool, so GoHard does
not translate between them.

### SDC

Tcl is split into words and never evaluated: a variable, a loop or a
procedure hides what is inside it. The commands GoHard reads are those
that name ports and that the tools share:

| Command | Quartus | Gowin | Radiant | nextpnr |
| --- | --- | --- | --- | --- |
| `create_clock` | yes | yes | yes | `-name`, `-period` only |
| `create_generated_clock` | yes | yes | yes | no |
| `set_clock_groups`, `set_clock_latency`, `set_clock_uncertainty` | yes | yes | yes | no |
| `set_input_delay`, `set_output_delay` | yes | yes | yes | no |
| `set_false_path` | yes | yes | yes | with both `-from` and `-to`; no effect yet |
| `set_max_delay`, `set_min_delay`, `set_multicycle_path` | yes | yes | yes | no |

nextpnr also takes a period with a unit but drops the unit, so
`"50 MHZ"` becomes 50 ns; GoHard warns. Sources: Quartus
[::quartus::sdc 1.5](https://resources.altera.com/quartushelp/current/tafs/tafs/tcl_pkg_sdc_ver_1.5.htm),
Gowin [SUG940-2.0.5E](https://cdn.gowinsemi.com.cn/SUG940E.pdf), Lattice
[Radiant Timing Constraints Methodology](https://www.latticesemi.com/api/document/download?id=53772);
nextpnr was measured. Libero's guide could not be fetched, so its
column is missing.

### Port names

Constraint files name the ports after synthesis. Measured with yosys
0.72 and its GHDL plugin:

| VHDL port | Name |
| --- | --- |
| `Clk : in std_logic` | `Clk`: the letter case of the declaration; tools compare case |
| `v : in std_logic_vector(7 downto 4)` | `v[3]` to `v[0]`: counted from 0 at the right end |
| `v : in std_logic_vector(0 to 1)` | `v(0)` is `v[1]` and `v(1)` is `v[0]` |
| `v : in std_logic_vector(5 downto 5)` | `v`: one bit has no index |
| `\Lo\` | `Lo`, when only letters, digits and `_` are inside |
| `\a-b\` | `\a-b\`, with the backslashes |
| an enumeration, an integer, an array of vectors | one vector of all its bits |
| a record `r` | one name per element, `r[field]`, nested `r[a][b]` (from `ghdl --synth`; the plugin crashes) |

GoHard's own netlist export must number bits the same way for these
files to keep working. Quartus, Vivado and Radiant synthesize the VHDL
themselves and keep its indices, so in QSF, XDC and PDC files, and in
the SDC files of their parts, `v(7)` of `v(7 downto 4)` is `v[7]`. There
GoHard does not check the bits of an enumeration, an integer, an array
of vectors or a slice such as `v[7:4]`. openXC7 reads XDC but numbers
bits as yosys does; GoHard uses the VHDL index for it too.

### No format of its own

GoHard reads the formats that exist and writes none of its own. Each flow
needs its native file anyway, users already have it, and a second source
would have to be kept equal to it. The data a common format would add,
which pin a board wires to what, comes from the board database.

## Parts and boards

`part` is an ordering number: `iCE40UP5K-SG48`, `LFE5U-25F-6BG381C`,
`GW1NR-LV9QN88PC6/I5`. `internal/parts` resolves it to the options of
nextpnr and to the package's user pins. Another family's part (Intel,
AMD) is accepted without pins.

| Family | Pins from | Committed |
| --- | --- | --- |
| iCE40 | Project IceStorm | yes (ISC) |
| ECP5 | Project Trellis | yes (CC0-1.0) |
| Gowin | the Apicula you install, through `chipdb` | no |
| boards | amaranth-boards | yes (BSD-2-Clause) |

[third_party/LICENSES](../third_party/LICENSES/README.md) has the
notices and why Gowin is not included. `tools/genparts` makes the data;
`genparts -check` compares it with the source databases, and the tests
check its hashes. A board name in `board` sets the part and shows the
board's names in the editor.

## Files checked by hand

The parsers read the 288 constraint files of four test corpora
(`TestRealFiles`) and Apicula's 20. For the files below, the numbers of
pins, I/O statements and clocks were compared with a text search, and
the statements left out were read:

| Files | Pins / IO / clocks | Not in the model |
| --- | --- | --- |
| Apicula `tangnano`, `tangnano1k`, `tangnano4k`, `tangnano20k`, `primer20k`, `honeycomb` `.cst` | 48/48, 48/48, 55/55, 64/62, 64/62, 4/0 | |
| Apicula `tangnano9k.cst`, `alu-simple-primer25k.cst` | 72/72, 24/24 | `INS_LOC`; one `IO_PORT` without `;`, a mistake in the file |
| open-logic `pinout.cst`, `timing.sdc` (Gowin) | 11/11, 1 clock | |
| JSON-for-VHDL `Lattice.lpf`, `Lattice_impl_1.lpf` | none (all comments) | |
| `mac.pcf` (icebox test) | 33 | |
| GRLIB `DE0_Nano`, `arrow-bemicro-sdk/leon3mp`, `terasic-sockit/leon3mp`, `leon3-terasic-de4/qsf_append` `.qsf` | 154/154, 145/101, 401/397, 0 | project settings |
| GRLIB `leon3-altera-de2-ep2c35/quartus.sdc`, `leon3-terasic-de4/default.sdc` | 4 and 2 clocks | Synplify `define_*` commands |
| GRLIB `leon3mp_quartus.sdc` (C5E kit) | 0 of 7 clocks | all inside `if` and `foreach` |
| open-logic `timing.xdc`, `pinout.xdc`; GRLIB `Arty-XC7A35TI`, `xilinx-kc705`, `Basys3_Master` `.xdc` | 68/68/1, 11/11/1, 109/109/1, 88/28/2, 0 (all comments) | `set_propagated_clock` |
| GRLIB `LIFCL-40-EVN`, `leon3-lattice-lifcl-40-evn/leon3mp`; open-logic `pinout` `.pdc` | 42/32/1, 37/31/0, 9/9/0 | `ldc_set_vcc`, `set_iobank` |
| SURF `Pgp3Gtx7Ip10G.xdc` | 0 of 2 clocks | clocks on pins inside an instance |

Gaps: clocks and exceptions on internal nets, pins and cells are passed
through unread; Tcl control flow hides what it holds; and no real LPF
with pins was found in the corpora, so LPF rests on the recorded nextpnr
runs and the board files. The check found two real mistakes: that
`IO_PORT`, and `SerialClock[3}` in one of PoC's `.xdc` files.

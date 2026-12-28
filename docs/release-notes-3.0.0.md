# GoHard 3.0.0

GoHard 3 goes from VHDL to hardware: it synthesises a design, proves its properties and, for three iCE40 parts, builds the bitstream with its own netlist. All of it runs without other tools except `gohard impl`, which needs nextpnr and a packer.

## New

* **Synthesis:** `gohard synth` and `gohard check --synth` infer the hardware of a design and report what synthesis rejects or builds differently from the simulation ([synth-subset.md], [synth-checks.md]). Netlists can be written for Yosys and nextpnr ([export.md]).
* **Bitstreams:** `gohard impl` builds for iCE40, ECP5 and Gowin and records the result. GoHard makes the netlist itself for the iCE40 UP5K, HX1K and HX8K; GHDL and Yosys make it for the others. `--incremental` starts from the build before ([impl.md], [techmap.md]).
* **Proofs:** `gohard check --formal` proves or refutes PSL directives and assertions. The simulator repeats each counterexample, and GoHard says so when it does not ([formal.md]).
* **Constraints:** pin and timing constraint files are checked against the ports, also in the editor ([constraints.md]).
* **Traces:** they are stored in chunks while the simulation runs, so memory hardly grows with them. `gohard trace diff` compares two, and `gohard check --replay` drives a design from one, also from a capture of hardware ([traces.md]).
* **Debugging:** the debugger steps back, stops at signal events and tells what caused a value. Surfer and the editor show the same moment.

## Before you upgrade

**Installing with Go:** the module path ends in `/v3`:

    go install github.com/connerohnesorge/gohard/v3/cmd/gohard@latest

With `/v2` in the path you stay on 2.x.

**Simulation results at time 0 can change.** These follow the standard:

* A signal starts with the value of its sources. One that a port drives has the port's default from time 0.
* An `out`, `inout` or `buffer` port that nothing drives is a source with its default for good, so it can turn a bus to `U`.
* An entity that reads its own `out` or `buffer` port sees what it drives itself.
* An `inertial` actual takes a delta cycle.

**These are errors now, or have an effect where they had none:**

* Port and generic maps in configurations take effect.
* A component port or generic that the entity does not have is an error, or a warning with `lenient: true`.
* A value outside the range of a port is an error.
* A field of a record keeps its range when an aggregate without names, or with `others`, gives the value. A value outside the range is an error.
* `natural(o) => n` in a port map needs a default of `o` that is in range.

**Names:** a renamed component follows the default binding. Unlabelled statements of an architecture are numbered after those of its entity, so some names in messages change.

## Good to know

* **Designs that GoHard cannot synthesise** can go through GHDL and Yosys with `gohard impl --frontend ghdl`.
* **Resets in proofs go by name.** A synchronous reset and an asynchronous load count as a reset only if the name says `rst` or `reset`. An asynchronous reset to a constant always counts. Every run lists what it took for a reset.
* **`unknown` is an answer.** Proofs are careful around resets, delta cycles and `X`, which may be any value.
* **Block RAM of an iCE40** can read as zero for the first few microseconds after configuration. Neither proofs nor simulation know that, so hold the reset a little longer if the design starts from a ROM.

## Known limits

* The equivalence proofs of the iCE40 path cover the designs of its test ([export.md, Equivalence]), not every design, and end at the mapped netlist. Nothing was tried on a board.
* No tool here can check an incremental ECP5 bitstream. Build in full for a release.
* After a small edit of a large iCE40 design nextpnr took 4.7 to 9.3 s. The goal was 6 s.
* The first progress of a simulation of NEORV32 with OSVVM comes after about 1.5 s, nearly all of it elaboration.
* A simulation does not support signals in packages yet.
* GoHard ships no Gowin pin tables.
* Readers for the reports of vendor tools were tested with made-up files only.

[constraints.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/constraints.md
[export.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/export.md
[formal.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/formal.md
[impl.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/impl.md
[synth-checks.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/synth-checks.md
[synth-subset.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/synth-subset.md
[techmap.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/techmap.md
[traces.md]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/traces.md
[export.md, Equivalence]: https://github.com/connerohnesorge/gohard/blob/v3.0.0/docs/export.md#equivalence

// Package impl is `gohard impl` (#84): it runs an open FPGA flow
// (synthesis with Yosys, place and route with nextpnr, the family's
// bitstream packer) and turns the result into one deterministic,
// tool-neutral implementation record, which is all the editor features
// (#87, #89) read. docs/impl.md documents the record.
//
// The programs run only through env.Executor, so tests replay recorded
// tool outputs (package replay) and no FPGA tool runs in CI. Nothing
// else in GoHard needs these tools.
//
// A Frontend supplies the netlist: VHDL reads the design with GHDL (its
// own Verilog output, or the Yosys plugin), RTLIL takes GoHard's
// unmapped netlist to Yosys, and Mapped takes a netlist GoHard mapped
// itself straight to nextpnr. Later stages add nothing here to plug in
// GoHard's own synthesis: they build one of these values.
package impl

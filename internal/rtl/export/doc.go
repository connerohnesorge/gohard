// Package export writes the RTL IR (package rtl) in the formats of the
// open FPGA tools (#92): RTLIL for Yosys, Yosys JSON for nextpnr and
// BLIF for ABC. It reads them back too, which lets GoHard take the
// netlists of other tools as oracles and check its own output without
// any tool. docs/export.md describes the formats.
//
//	text, err := export.RTLIL(d, export.Options{Texts: texts})
//
// Every function is pure: the same design gives the same bytes (P1),
// whatever order it was built in. A design goes through three forms:
//
//	rtl.Design -Normalize-> rtl.Design -FromDesign-> Netlist -> text
//
// and back through ReadRTLIL, ReadJSON or ReadBLIF and
// Netlist.Design. RTLIL holds the whole netlist: reading it back gives
// the normalized design, except for the type table, aliases, notes and
// file hashes. JSON has no assignments and BLIF has no words, so those
// give another design with the same behaviour.
//
// EQY and SBY write the harness that proves a design equivalent to a
// reference netlist (#94).
package export

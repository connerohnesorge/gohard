// Package techmap maps the RTL IR to the primitives of the iCE40 family
// and estimates how fast the result is (#99). Map is a pure function; its
// netlist goes to nextpnr through package export:
//
//	mapped, report, err := techmap.Map(d, techmap.Options{})
//	json, err := export.JSON(mapped, export.Options{Mapped: true})
//
// See docs/techmap.md for the passes, the choices and the measurements.
package techmap

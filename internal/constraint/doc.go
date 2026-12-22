// Package constraint reads the pin, I/O and clock constraint files of
// FPGA flows into one vendor-neutral model (#81) and checks them
// against the top entity's ports and the part (#82): PCF
// (nextpnr-ice40), LPF (nextpnr-ecp5, Diamond), CST (nextpnr-himbaechel,
// Gowin EDA), and, read only as data, the Tcl-based SDC, QSF, XDC and
// PDC.
//
// Parse never fails and never panics: a File holds every byte of its
// text in Items, what it understood in Constraints, and what it did not
// in Problems. Tcl is split into words and never evaluated.
// docs/constraints.md records the model, the mapping of each format and
// the port naming rule, with the measurements behind them.
package constraint

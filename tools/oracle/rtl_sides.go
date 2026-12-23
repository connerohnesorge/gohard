package main

import "regexp"

// The sides of the proofs, for the list in rtl_allow.go: the IR, what GHDL
// makes, once Yosys has read it, and the mapped netlist.

func bramMemory() []memRule {
	return []memRule{{regexp.MustCompile(`^mem$`), 512, 8, 9, 1, 1, false,
		true, 1}}
}

// socMemories are systemMemories, and the two FIFOs of the fetch unit,
// which are read without a clock. GHDL reads all of them so, with a
// register behind.
func socMemories(rom, ram, fifo string, open bool) []memRule {
	at := regexp.MustCompile
	return []memRule{
		{at(rom), 256, 32, 8, 1, 0, open, true, 1},
		{at(`^regfile$`), 32, 32, 5, 2, 1, open, false, 1},
		{at(ram), 2048, 8, 11, 1, 1, open, false, 4},
		{at(fifo), 2, 17, 1, 1, 1, true, false, 2},
	}
}

// The x that docs/export.md gives a meaning: 0, on both sides of the
// proof of the system. Those of the IR are the clock of a read port
// without one, and the enable of the memory that is a ROM. GHDL has the
// default of a choice that cannot happen as well.
func irX(typ, pin string) bool {
	return typ == "$mem_v2" && pin == "RD_CLK" ||
		typ == "" && pin == `\en`
}

func ghdlX(typ, pin string) bool {
	return typ == "$mem_v2" && pin == "RD_CLK" ||
		(typ == "$mux" || typ == "$pmux") && pin == "A"
}

// The ports of the designs that are in slice.txt alone.
var (
	blinkyPorts = []proofPort{{"clk", 1, false}, {"rst", 1, false},
		{"go", 1, false}, {"led", 2, true}}
	carryPorts = []proofPort{{"clk", 1, false}, {"a", 11, false},
		{"b", 11, false}, {"minus", 1, false}, {"sum", 12, true}}
)

// sides are the rules of a design.
var sides = map[string]sideRule{
	"macc ir":         {top: "macc", ports: maccPorts},
	"macc ghdl":       {top: "macc", ports: maccPorts},
	"macc netlist":    {top: "macc", ports: maccPorts, mapped: true},
	"bram ir":         {top: "bram", ports: bramPorts, mems: bramMemory()},
	"bram ghdl":       {top: "bram", ports: bramPorts, mems: bramMemory()},
	"bram netlist":    {top: "bram", ports: bramPorts, mapped: true},
	"blinky_fsm ir":   {top: "blinky_fsm", ports: blinkyPorts, init: true},
	"blinky_fsm ghdl": {top: "blinky_fsm", ports: blinkyPorts, x: ghdlX},
	"blinky_fsm netlist": {top: "blinky_fsm", ports: blinkyPorts,
		mapped: true},
	"carry ir":      {top: "carry", ports: carryPorts},
	"carry ghdl":    {top: "carry", ports: carryPorts},
	"carry netlist": {top: "carry", ports: carryPorts, mapped: true},
	"soc ir": {top: "soc", ports: systemPorts, mems: socMemories(
		`^\$rom\$rom_access$`,
		`spram$`,
		`fifo$`,
		false,
	), x: irX, open: true, init: true},
	"soc ghdl": {top: "soc", ports: systemPorts, mems: socMemories(
		`^n\d+$`, `spram$`, `fifo$`, true), x: ghdlX,
		open: true},
	"soc netlist": {top: "soc", ports: systemPorts, mapped: true},
}

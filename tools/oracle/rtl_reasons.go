package main

import "strings"

// kindReasons say why every change of a kind does nothing.
var kindReasons = map[string]string{
	"none":            "nothing is changed, the reader wrote it again",
	"wire name":       "no proof looks for this name",
	"port order":      "all tools connect ports by name",
	"wire more":       "nothing reads or drives the wire",
	"attribute src":   "it says where something came from",
	"attributes gone": "they say where something came from",
}

// mutantReasons are the reasons of single mutants: of those of a kind whose
// place has some text.
var mutantReasons = []struct{ kind, place, why string }{
	{"cell gone", `$ghdl.v:992$not$114`, "no cell reads what it drove, or " +
		"the list would refuse this (R3)"},
	{"parameter bit", `\RD_CE_OVER_SRST[`, "the port has no reset"},
	{"pin 1", `mac16 \CI[0]`, "no adder takes this carry: the parameters " +
		"that choose it have their defaults"},
	{"pins swapped", `$add$_p0`, "a product is the same either way, but " +
		"that is hard for SAT"},
	{"pins swapped", `macc \:6: `, "a product is the same either way"},
	{"pins swapped", `$or$exec_comb$58`, "an or is the same either way"},
	{"pins swapped", `$ghdl.v:5789$or$609`, "an or is the same either way"},
	{"connection other", `\n3307[29]`, "only other names of the net read " +
		"this one, the register reads the mux"},
	{"pin 1", `neorv32_bus_switch_rtl)%238c2638b4 $mux$_p0 \B[4]`, "the " +
		"upper bit of the number of the core, which only the debug " +
		"module reads, and this system has none"},
	{"cell type", `cpu_control_inst.ctrl%5B107%5D \SB_DFFR is ` +
		`\SB_DFFSR`, "it starts the shifter, whose state the same " +
		"reset holds at 0, and whose word and count nothing reads before " +
		"they are loaded again"},
	{"init more", `\rstn_ext_o`, "only the debugger and the watchdog " +
		"read this reset, and this system has neither"},
	{"init bit", `\exec[113]`, "the reset of the core is on in the first " +
		"clock cycle, and it is an asynchronous one"},
}

// reasonOf returns why the change of a line of the mutants does nothing.
// The hash of the recording does not cover these texts.
func reasonOf(line string) string {
	for _, r := range mutantReasons {
		if strings.Contains(line, ": "+r.kind+": ") &&
			strings.Contains(line, r.place) {
			return r.why
		}
	}
	for _, k := range sortedKeys(kindReasons) {
		if strings.Contains(line, ": "+k+": ") {
			return kindReasons[k]
		}
	}
	return ""
}

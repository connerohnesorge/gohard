package parts

import "slices"

// ecp5IOTypes are the IO_TYPE values of prjtrellis-db's BASE_TYPE
// setting, without its INPUT_, OUTPUT_ and BIDIR_ prefixes.
var ecp5IOTypes = []string{"BLVDS25", "BLVDS25E", "HSUL12", "HSUL12D",
	"LVCMOS12", "LVCMOS12D", "LVCMOS15", "LVCMOS15D", "LVCMOS18",
	"LVCMOS18D", "LVCMOS25", "LVCMOS25D", "LVCMOS33", "LVCMOS33D",
	"LVDS", "LVDS25E", "LVPECL33", "LVPECL33E", "LVTTL33", "MLVDS25",
	"MLVDS25E", "SLVS", "SSTL135D_I", "SSTL135D_II", "SSTL135_I",
	"SSTL135_II", "SSTL15D_I", "SSTL15D_II", "SSTL15_I", "SSTL15_II",
	"SSTL18D_I", "SSTL18D_II", "SSTL18_I", "SSTL18_II", "SUBLVDS"}

// gowinIOTypes are the I/O standards gowin_pack 0.35 can write.
var gowinIOTypes = []string{"BLVDS25", "BLVDS25E", "HSTL15D_I",
	"HSTL15_I", "HSTL18D_I", "HSTL18D_II", "HSTL18_I", "HSTL18_II",
	"LVCMOS12", "LVCMOS12D", "LVCMOS15", "LVCMOS15D", "LVCMOS18",
	"LVCMOS18D", "LVCMOS25", "LVCMOS25D", "LVCMOS33", "LVCMOS33D",
	"LVDS", "LVDS25", "LVDS25E", "LVDS_E", "LVPECL33", "LVPECL33E",
	"LVTTL33", "MINILVDS", "MIPI", "MLVDS25", "MLVDS25E", "MLVDS_E",
	"PCI33", "PPLVDS", "RSDS", "RSDS25", "RSDS25E", "RSDS_E",
	"SSTL15", "SSTL15D", "SSTL18D_I", "SSTL18D_II", "SSTL18_I",
	"SSTL18_II", "SSTL25D_I", "SSTL25D_II", "SSTL25_I", "SSTL25_II",
	"SSTL33D_I", "SSTL33D_II", "SSTL33_I", "SSTL33_II"}

var onOff = []string{"OFF", "ON"}

var ioValues = map[Family]map[string][]string{
	ECP5: {
		"IO_TYPE":  ecp5IOTypes,
		"DRIVE":    {"4", "8", "12", "16"},
		"PULLMODE": {"DOWN", "NONE", "UP"},
		"SLEWRATE": {"FAST", "SLOW"},
		"CLAMP":    onOff, "HYSTERESIS": onOff, "OPENDRAIN": onOff,
		"DIFFRESISTOR": {"OFF", "100"},
		"TERMINATION":  {"OFF", "50", "75", "150"},
	},
	Gowin: {
		"IO_TYPE":    gowinIOTypes,
		"DRIVE":      {"2", "4", "6", "8", "12", "16", "20", "24"},
		"PULL_MODE":  {"DOWN", "KEEPER", "NONE", "UP"},
		"SLEW_RATE":  {"FAST", "SLOW"},
		"OPEN_DRAIN": onOff,
	},
}

// IOValues returns the values the family's open tools take for an I/O
// attribute of its constraint format, or nil when GoHard has no list.
func (f Family) IOValues(attr string) []string {
	return ioValues[f][attr]
}

// IOAttrs returns the attributes IOValues lists, sorted.
func (f Family) IOAttrs() []string {
	var out []string
	for _, a := range []string{"CLAMP", "DIFFRESISTOR", "DRIVE",
		"HYSTERESIS", "IO_TYPE", "OPENDRAIN", "OPEN_DRAIN", "PULLMODE",
		"PULL_MODE", "SLEWRATE", "SLEW_RATE", "TERMINATION"} {
		if len(ioValues[f][a]) > 0 {
			out = append(out, a)
		}
	}
	return slices.Clip(out)
}

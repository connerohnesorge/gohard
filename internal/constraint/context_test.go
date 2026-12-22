package constraint

import "testing"

func TestContext(t *testing.T) {
	for _, c := range []struct {
		path, text string // the cursor is at the end
		want       Want
		word       string
		attr       string
	}{
		{"a.pcf", "set_io le", WantPort, "le", ""},
		{"a.pcf", "x\nset_io -nowarn -pullup yes ", WantPort, "", ""},
		{"a.pcf", "set_io -pullup ", WantNothing, "", ""},
		{"a.pcf", "set_io led[0] 1", WantPin, "1", ""},
		{"a.pcf", "set_io led[0] 1 ", WantNothing, "", ""},
		{"a.pcf", "set_frequency ", WantPort, "", ""},
		{"a.pcf", "set_frequency clk ", WantNothing, "", ""},
		{"a.pcf", "set_i", WantNothing, "", ""},
		{"a.pcf", "# set_io ", WantNothing, "", ""},
		{"a.lpf", `LOCATE COMP "le`, WantPort, "le", ""},
		{"a.lpf", `LOCATE COMP "led[0]" SITE "B`, WantPin, "B", ""},
		{"a.lpf", `BLOCK X;IOBUF PORT "`, WantPort, "", ""},
		{"a.lpf", `IOBUF PORT "led[0]" IO`, WantAttr, "IO", ""},
		{"a.lpf", `IOBUF PORT "led[0]" DRIVE=4 IO_TYPE=LV`, WantValue,
			"LV", "IO_TYPE"},
		{"a.lpf", `FREQUENCY PORT "c`, WantPort, "c", ""},
		{"a.lpf", `FREQUENCY PORT "clk" `, WantNothing, "", ""},
		{"a.cst", `IO_LOC "le`, WantPort, "le", ""},
		{"a.cst", `IO_LOC "led[0]" 1`, WantPin, "1", ""},
		{"a.cst", `IO_PORT "led[0]" PULL_MODE=`, WantValue, "",
			"PULL_MODE"},
		{"a.cst", `// IO_LOC "`, WantNothing, "", ""},
		{"a.sdc", "create_clock -period 10 [get_ports {cl", WantPort,
			"cl", ""},
		{"a.sdc", "create_clock -period 10 [get_ports led[", WantPort,
			"led[", ""},
		{"a.sdc", "create_clock ", WantNothing, "", ""},
		{"a.qsf", "set_location_assignment PIN_A", WantPin, "A", ""},
		{"a.qsf", "set_location_assignment PIN_A1 -to l", WantPort, "l",
			""},
		{"a.xdc", "set_property PACKAGE_PIN W", WantPin, "W", ""},
		{"a.xdc", "set_property PACKAGE_PIN W5 [get_ports ", WantPort,
			"", ""},
		{"a.pdc", "ldc_set_location -site {", WantPin, "", ""},
		{"a.pcf", "", WantNothing, "", ""},
	} {
		f := Parse(c.path, FormatOf(c.path), []byte(c.text+"\nset_io"))
		want, start, attr := f.Context(len(c.text))
		if want != c.want || c.text[start:] != c.word &&
			want != WantNothing || attr != c.attr {
			t.Errorf("%s: %d %q %q", c.text, want, c.text[start:], attr)
		}
	}
}

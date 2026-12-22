package main

// An edit replaces Old, which occurs once in File, by New.
type edit struct {
	Name, File, Old, New string
	// Same marks an edit that does not change what the outputs show, or
	// only after more cycles than are simulated.
	Same bool
}

// A group is a design with the edits that are tried on it, each from the
// same build before.
type group struct {
	Design, Target string
	// Testbench writes Design.vec; Cycles is the bound of its loop,
	// which is raised to minCycles.
	Testbench, Cycles string
	// Generic is NAME=VALUE for every build.
	Generic string
	Edits   []edit
}

// groups are scripted edits of one file, as a designer makes them: a
// constant, an operator, a condition, a width, one more instance.
var groups = []group{
	{Design: "lanes", Target: "hx8k", Testbench: "lanes_tb",
		Cycles: "0 to 5099", Edits: []edit{
			{Name: "tap of the shift registers", File: "lanes.vhd",
				Old: "lfsr(13) xor", New: "lfsr(11) xor"},
			{Name: "another tap", File: "lanes.vhd",
				Old: "lfsr(10) xor d", New: "lfsr(9) xor d"},
			{Name: "subtract", File: "lanes.vhd",
				Old: "acc + product", New: "acc - product"},
			{Name: "operand", File: "lanes.vhd",
				Old: "times(lfsr(7 downto 0)",
				New: "times(lfsr(8 downto 1)"},
			{Name: "rotate", File: "lanes.vhd",
				Old: "rotate_left(mixed, 1)",
				New: "rotate_left(mixed, 3)"},
			{Name: "operator", File: "lanes.vhd",
				Old: ") xor sums(to", New: ") + sums(to"},
			{Name: "output bits", File: "lanes.vhd",
				Old: "mixed(7 downto 0))", New: "mixed(8 downto 1))"},
			{Name: "wider counter", File: "lanes.vhd",
				Old: "count : unsigned(9 downto 0)",
				New: "count : unsigned(10 downto 0)"},
			{Name: "counter step", File: "lanes.vhd",
				Old: "count + 1", New: "count + 3"},
			{Name: "seeds", File: "lanes.vhd",
				Old: "2677 * i", New: "2679 * i"},
			{Name: "one more lane", File: "lanes.vhd",
				Old: ":= 27", New: ":= 28"},
			{Name: "comment", File: "lanes.vhd",
				Old: "-- One lane:", New: "-- A lane:", Same: true},
		}},
	{Design: "tally", Target: "hx1k", Testbench: "tally_tb",
		Cycles: "0 to 299", Edits: []edit{
			{Name: "limits", File: "tally.vhd",
				Old: "5 + 2 * i", New: "6 + 2 * i"},
			{Name: "ready in another state", File: "tally.vhd",
				Old: "'1' when mode = done",
				New: "'1' when mode = counting"},
			{Name: "enable", File: "tally.vhd",
				Old: "'0';\n    u_lane", New: "'1';\n    u_lane"},
			{Name: "step of the lanes", File: "tally_lane.vhd",
				Old: "count /= LIMIT", New: "count < LIMIT - 1"},
			{Name: "reset value", File: "tally_lane.vhd",
				Old: "count <= (others => '0')",
				New: "count <= (0 => '1', others => '0')"},
		}},
	{Design: "rom", Target: "up5k", Testbench: "rom_tb",
		Cycles: "0 to 599", Edits: []edit{
			{Name: "contents", File: "rom.vhd",
				Old: "+ 4660", New: "+ 4661"},
			{Name: "write data", File: "rom.vhd",
				Old: "(15 downto 2 => din(1))",
				New: "(15 downto 2 => din(0))"},
		}},
	{Design: "mac", Target: "up5k", Testbench: "mac_tb",
		Cycles: "0 to 399", Edits: []edit{
			{Name: "output logic", File: "mac.vhd",
				Old: "sum(31 downto 16) xor", New: "sum(31 downto 16) and"},
			{Name: "operand logic", File: "mac.vhd",
				Old: "signed(b xor a)", New: "signed(b and a)"},
		}},
}

// ecp5 are edits of lanes on an LFE5U-25F.
var ecp5 = group{Design: "lanes", Target: "ecp5", Generic: "N=40",
	Edits: []edit{
		{Name: "another tap", File: "lanes.vhd",
			Old: "lfsr(10) xor d", New: "lfsr(9) xor d"},
		{Name: "operator", File: "lanes.vhd",
			Old: ") xor sums(to", New: ") + sums(to"},
		{Name: "wider counter", File: "lanes.vhd",
			Old: "count : unsigned(9 downto 0)",
			New: "count : unsigned(10 downto 0)"},
		{Name: "output bits", File: "lanes.vhd",
			Old: "mixed(7 downto 0))", New: "mixed(8 downto 1))"},
	}}

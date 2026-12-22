package impl

import (
	"errors"
	"fmt"
	"strings"
)

// File is an input of the flow. Path is relative to the project root
// with slashes (absolute for a file outside it); the tools read it from
// there, and Data is what GoHard read, whose hash the record keeps.
type File struct {
	Path string
	Data []byte
	// Role is "vhdl", "constraints" or "netlist".
	Role string
	// Library is the library of a VHDL file.
	Library string
}

// Frontend supplies the netlist of a design. Name is recorded; Plan
// says how the flow gets from the design to a mapped netlist, with its
// intermediate files in dir (relative to the project root).
type Frontend interface {
	Name() string
	Plan(dir string) (Plan, error)
}

// Plan is what a Frontend asks the flow to do. Either Mapped is set, or
// the steps run and Yosys maps what Load reads.
type Plan struct {
	// Inputs are recorded with their hashes.
	Inputs []File
	// Generics are the top-level generics, NAME=VALUE, as recorded.
	Generics []string
	// Write are files the flow writes before the first step; Path is
	// relative to the project root.
	Write []File
	// Steps run before Yosys.
	Steps []Step
	// Plugins are the Yosys plugins to load, Load the Yosys commands
	// that read the unmapped design.
	Plugins []string
	Load    []string
	// Mapped is a technology-mapped Yosys JSON netlist: Yosys does not
	// run at all.
	Mapped []byte
}

// Step is one program run.
type Step struct {
	Name string // names the log file
	Tool string // program name, looked up on PATH
	Args []string
	// Stdout, when set, is the file standard output is written to.
	Stdout string
	// Outputs are the files the program writes.
	Outputs []string
}

// VHDL is the front end that reads VHDL with GHDL.
type VHDL struct {
	// Files are in analysis order.
	Files []File
	// Standard is "1993", "2002", "2008" or "2019".
	Standard string
	// Top is the top-level entity, Generics its NAME=VALUE overrides.
	Top      string
	Generics []string
	// Plugin imports the design with the GHDL plugin of Yosys (`yosys
	// -m ghdl`) instead of `ghdl --synth --out=verilog`. The plugin
	// keeps no source locations, and the pinned version crashes on for
	// generate statements (docs/impl.md).
	Plugin bool
}

// Name implements Frontend.
func (v VHDL) Name() string {
	if v.Plugin {
		return "ghdl-plugin"
	}
	return "ghdl"
}

// Plan implements Frontend.
func (v VHDL) Plan(dir string) (Plan, error) {
	if len(v.Files) == 0 {
		return Plan{}, errors.New("the design has no VHDL files")
	}
	std, ok := map[string]string{"1993": "93", "2002": "02",
		"2008": "08", "2019": "19"}[v.Standard]
	if !ok {
		return Plan{}, fmt.Errorf("GHDL has no standard %q", v.Standard)
	}
	// PSL and assertions have no hardware, and GHDL writes a PSL cover
	// as Verilog that Yosys cannot read.
	args := []string{"--no-formal", "--std=" + std}
	for _, g := range v.Generics {
		args = append(args, "-g"+g)
	}
	lib := ""
	for _, f := range v.Files {
		if f.Library != lib {
			lib = f.Library
			args = append(args, "--work="+lib)
		}
		if strings.HasPrefix(f.Path, "-") {
			return Plan{}, fmt.Errorf("GHDL would read the file name "+
				"%q as an option", f.Path)
		}
		args = append(args, f.Path)
	}
	args = append(args, "-e", v.Top)
	p := Plan{Inputs: v.Files, Generics: v.Generics}
	if v.Plugin {
		line, err := yosysCommand(append([]string{"ghdl"}, args...)...)
		p.Plugins, p.Load = []string{"ghdl"}, []string{line}
		return p, err
	}
	out := dir + "/design.v"
	p.Steps = []Step{{
		Name: "ghdl", Tool: "ghdl",
		Args:   append([]string{"--synth", "--out=verilog"}, args...),
		Stdout: out,
	}}
	line, err := yosysCommand("read_verilog", out)
	p.Load = []string{line}
	return p, err
}

// RTLIL is the front end for an unmapped netlist in Yosys's RTLIL text
// form: GoHard's own synthesis exports it (#92) and Yosys maps it.
type RTLIL struct {
	// Text is the RTLIL design; Inputs are the files it was made from
	// (the VHDL sources, or the RTLIL file itself).
	Text   []byte
	Inputs []File
}

// Name implements Frontend.
func (RTLIL) Name() string { return "rtlil" }

// Plan implements Frontend.
func (r RTLIL) Plan(dir string) (Plan, error) {
	name := dir + "/design.il"
	line, err := yosysCommand("read_rtlil", name)
	return Plan{Inputs: r.Inputs, Load: []string{line},
		Write: []File{{Path: name, Data: r.Text}}}, err
}

// Mapped is the front end for a netlist that is already mapped to the
// family's primitives, as Yosys JSON: GoHard's own iCE40 mapping (#99).
// It goes straight to nextpnr.
type Mapped struct {
	JSON   []byte
	Inputs []File
}

// Name implements Frontend.
func (Mapped) Name() string { return "mapped" }

// Plan implements Frontend.
func (m Mapped) Plan(string) (Plan, error) {
	return Plan{Inputs: m.Inputs, Mapped: m.JSON}, nil
}

// yosysCommand joins words into one line of a Yosys script, which has
// no quoting a pass would undo.
func yosysCommand(words ...string) (string, error) {
	for _, w := range words {
		if w == "" || strings.ContainsAny(w, " \t\r\n;#\"'\\") {
			return "", fmt.Errorf("%q cannot be passed to Yosys: it "+
				"has a space, a quote, a backslash, ; or #", w)
		}
	}
	return strings.Join(words, " "), nil
}

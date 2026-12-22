package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// The equiv section (#94) compares the RTL IR that GoHard makes of the
// synthesis corpus and of NEORV32 with the netlist GHDL makes of the
// same VHDL. EQY is not among the tools of the project, so nothing here
// has run it: SymbiYosys miters (export.SBY) and Yosys's equiv passes
// stand in.
//
// GHDL's netlist is the reference: where it is 0 or 1, GoHard's must be
// the same (docs/semantics.md, Q6). Every design ends with one verdict:
//
//	proven      for all inputs, from power-up on, by ABC's pdr
//	inductive   as proven, but by register correspondence (export.Step)
//	            and a bounded check of the first steps
//	bounded     no difference in the first N steps; a longer proof ran
//	            out of time
//	differs     with an entry of gaps.txt that says why
//	undecided   nothing was shown; also in gaps.txt
//	rejected    GoHard has no netlist, for the reason that is recorded
//
// Where a design is patched because GHDL cannot synthesize a part of it,
// the recording lists what was replaced: the verdict is not about it.
//
// A verdict of a proof counts only beside that of the same harness for
// GoHard's netlist with a fault, which must be refuted.

const equivDir = "testdata/synth/oracle"

const equivHeader = "# Recorded by go run ./tools/oracle --update equiv\n"

// equivCase is one design of the section.
type equivCase struct {
	name string
	// dir is the design in testdata/synth, if it is not name.
	dir string
	// ghdl are more options than --std=08, before the files.
	ghdl string
	// verilog takes GHDL's netlist by way of Verilog, where the plugin
	// of Yosys fails.
	verilog bool
	// patch replaces expressions GHDL cannot synthesize, in the text
	// both tools read; what it changes is not compared.
	patch []string
	// neorv32 is the entity and generics of a design of the submodule.
	neorv32  string
	generics string
	// instants makes a step of the proof one instant, where GHDL has a
	// latch or GoHard more than one clock.
	instants bool
	// tristate turns the internal three-state buses into logic.
	tristate bool
	// fix is a command for GHDL's netlist.
	fix string
	// cuts chooses the inductive proof.
	cuts bool
	// timeout and depth bound the proof and the bounded check.
	timeout, depth int
}

// equivSpecial are the corpus designs that need more than the default.
var equivSpecial = map[string]equivCase{
	// Its sum starts unknown and stays so in VHDL. Only an induction,
	// which gives it a value, compares its adder.
	"counters-ok": {verilog: true, cuts: true},
	"flow-ok":     {verilog: true},
	// GHDL makes a latch of the register held, which loads itself.
	"fsm-states":   {ghdl: "--latches", instants: true},
	"hierarchy-ok": {verilog: true, tristate: true},
	"latch":        {ghdl: "--latches"},
	"latches": {ghdl: "--latches", patch: []string{
		"if load = '1' then\n      part <=", "if true then\n      part <=",
	}},
	"memories-ok": {verilog: true},
	// Products of the same state are the same logic; pdr alone has no
	// answer for them.
	"multiply-ok": {verilog: true, cuts: true},
	"operators": {verilog: true, patch: append([]string{
		"sa rem sc", "sc",
		"sa mod sc", "sc",
		"i rem (n + 1)", "0",
		"i mod (n + 1)", "0",
		"rotate_left(ua, to_integer(uc))", "ua",
		"rotate_right(ua, to_integer(uc))", "ua",
		"resize(sa, 4)", "sa(3 downto 0)",
	}, ghdlCannot...)},
	"registers-ok": {verilog: true},
	// Yosys stops at a priority between ports of different clocks, which
	// VHDL does not define either: the order of the two processes.
	"shared-ram": {ghdl: "-frelaxed",
		fix: "setparam -set PRIORITY_MASK 2'b00 t:$memwr_v2"},
	"shared-variable": {ghdl: "-frelaxed"},
}

// ghdlCannot are the expressions of operators that GHDL rejects.
var ghdlCannot = []string{"a ror n", "a", "abs i", "0", "i ** 2", "0"}

// equivParts are the parts of corpus designs that would hide the rest.
var equivParts = []equivCase{
	{name: "operators-ghdl", dir: "operators", verilog: true,
		patch: ghdlCannot},
	{name: "latches-part", dir: "latches", ghdl: "--latches"},
}

// equivNEORV32 are the design targets of #71.
var equivNEORV32 = []equivCase{
	{name: "neorv32_cpu", neorv32: "neorv32_cpu", verilog: true,
		cuts: true, timeout: 1800, depth: 12},
	{name: "neorv32_up5k", neorv32: "neorv32_top", verilog: true,
		generics: "CLOCK_FREQUENCY=12000000 BOOT_MODE_SELECT=2 " +
			"IMEM_EN=true IMEM_SIZE=1024 DMEM_EN=true DMEM_SIZE=64 " +
			"IO_GPIO_NUM=4 IO_UART0_EN=true IO_CLINT_EN=true",
		cuts: true, timeout: 1800, depth: 12},
}

func equivCases(x *ctx) ([]equivCase, error) {
	fs, err := filepath.Glob(filepath.Join(x.root, "testdata", "synth",
		"*", "top.vhd"))
	if err != nil || len(fs) == 0 {
		return nil, err
	}
	var out []equivCase
	for _, f := range fs {
		c := equivSpecial[filepath.Base(filepath.Dir(f))]
		c.name = filepath.Base(filepath.Dir(f))
		c.timeout, c.depth = max(c.timeout, 300), max(c.depth, 30)
		out = append(out, c)
	}
	for _, c := range equivParts {
		c.timeout, c.depth = 300, 30
		out = append(out, c)
	}
	return append(out, equivNEORV32...), nil
}

// equivDesign is one design, ready for the tools.
type equivDesign struct {
	equivCase
	// files are the VHDL files in order, then the data files.
	files []namedFile
	vhdl  int // how many of files are VHDL
	top   string
	lib   string
	d     *rtl.Design // nil if GoHard rejects the design
	why   string      // the first error then
	// bad is d with a fault that changes what the outputs do.
	bad   *rtl.Design
	fault string
}

const neorv32Dir = "testdata/neorv32"

// loadEquiv reads and lowers a design. It runs no tool.
func loadEquiv(x *ctx, c equivCase) (*equivDesign, error) {
	key := "equiv " + c.name
	if v, ok := x.plans[key].(*equivDesign); ok {
		return v, nil
	}
	e := &equivDesign{equivCase: c, top: "top", lib: "work"}
	add := func(name, rel string) error {
		b, err := readRepo(x.root, rel)
		if err == nil {
			e.files = append(e.files, namedFile{name, b})
		}
		return err
	}
	if c.neorv32 != "" {
		e.top, e.lib = c.neorv32, "neorv32"
		list, err := readRepo(x.root, neorv32Dir+"/rtl/file_list_core.f")
		if err != nil {
			return nil, fmt.Errorf("%w: git submodule update --init %s",
				err, neorv32Dir)
		}
		for _, f := range strings.Fields(string(list)) {
			f = strings.TrimPrefix(f, "$NEORV32_HOME/")
			if err := add(f, neorv32Dir+"/"+f); err != nil {
				return nil, err
			}
		}
		e.vhdl = len(e.files)
	} else {
		if e.dir == "" {
			e.dir = c.name
		}
		dir := "testdata/synth/" + e.dir
		if err := add("top.vhd", dir+"/top.vhd"); err != nil {
			return nil, err
		}
		e.vhdl = 1
		t := string(e.files[0].data)
		for i := 0; i < len(c.patch); i += 2 {
			if strings.Count(t, c.patch[i]) != 1 {
				return nil, fmt.Errorf("%s: no single %q", c.name,
					c.patch[i])
			}
			t = strings.Replace(t, c.patch[i], c.patch[i+1], 1)
		}
		e.files[0].data = []byte(t)
		if _, err := os.Stat(filepath.Join(x.root, dir,
			"rom.txt")); err == nil {
			if err := add("rom.txt", dir+"/rom.txt"); err != nil {
				return nil, err
			}
		}
	}
	if err := e.lower(x); err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	if e.d != nil {
		if err := e.inject(); err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
	}
	x.plans[key] = e
	return e, nil
}

// lower elaborates the design as gohard synth does.
func (e *equivDesign) lower(x *ctx) error {
	cfg := config.Defaults()
	cfg.Standard = "2008"
	cfg.Lenient = strings.Contains(e.ghdl, "-frelaxed")
	var in sema.Input
	folders := map[string]bool{}
	for _, f := range e.files[:e.vhdl] {
		in.Files = append(in.Files, sema.Source{Path: f.name,
			Text: synth.Strip(f.data)})
		folders[path.Dir(f.name)] = true
	}
	if e.lib != "work" {
		l := config.Library{Name: e.lib}
		for _, f := range slices.Sorted(maps.Keys(folders)) {
			l.Folders = append(l.Folders, config.Folder{Path: f})
		}
		cfg.Libraries = []config.Library{l}
	}
	in.Config, in.Jobs = cfg, env.Sequential{}
	r := sema.Analyze(in)
	for _, d := range r.Diagnostics {
		if d.Severity == diag.Error {
			return fmt.Errorf("%s:%d: %s", d.Path, d.Line, d.Message)
		}
	}
	o := synth.Options{Top: e.lib + "." + e.top}
	if e.neorv32 == "" {
		o.Env = elab.InterpOptions{FS: realenv.New(realenv.Options{
			Dir: filepath.Join(x.root, "testdata", "synth", e.dir),
		}).FS}
	}
	for _, g := range strings.Fields(e.generics) {
		n, v, _ := strings.Cut(g, "=")
		o.Generics = append(o.Generics, hier.Override{Name: n, Value: v})
	}
	d, ds := synth.Elaborate(r, o)
	e.d = d
	if d != nil {
		return rtl.Validate(d)
	}
	for _, g := range ds {
		if g.Severity == diag.Error {
			e.why = fmt.Sprintf("%s:%d: %s: %s", g.Path, g.Line, g.Code,
				g.Message)
			return nil
		}
	}
	return errors.New("no design and no error")
}

// equivFaults are small mistakes of a synthesis tool. Each reports
// whether it changed the cell.
var equivFaults = []struct {
	name string
	do   func(c *rtl.Cell) bool
}{
	{"or for and", kindFault(rtl.And, rtl.Or)},
	{"plus for minus", kindFault(rtl.Sub, rtl.Add)},
	{"minus for plus", kindFault(rtl.Add, rtl.Sub)},
	{"unequal for equal", kindFault(rtl.Eq, rtl.Ne)},
	{"or for xor", kindFault(rtl.Xor, rtl.Or)},
	{"exchanged mux inputs", func(c *rtl.Cell) bool {
		c.A, c.B = c.B, c.A
		return c.Kind == rtl.Mux
	}},
	{"no enable", func(c *rtl.Cell) bool {
		if c.Kind != rtl.Dff || len(c.Reg.En) == 0 {
			return false
		}
		c.Reg.En = nil
		return true
	}},
	{"new data on a collision", func(c *rtl.Cell) bool {
		if c.Kind != rtl.Mem || len(c.Mem.Reads) == 0 ||
			len(c.Mem.Reads[0].Collide) == 0 ||
			c.Mem.Reads[0].Collide[0] != rtl.ReadOld {
			return false
		}
		c.Mem.Reads[0].Collide[0] = rtl.ReadNew
		return true
	}},
}

func kindFault(from, to rtl.Kind) func(c *rtl.Cell) bool {
	return func(c *rtl.Cell) bool {
		ok := c.Kind == from
		if ok {
			c.Kind = to
		}
		return ok
	}
}

// inject chooses the fault that random inputs take longest to show, as
// the nearest to a mistake a proof could miss; without any, an output
// is inverted.
func (e *equivDesign) inject() error {
	text := rtl.Encode(e.d)
	if e.neorv32 != "" {
		return e.injectCPU(text)
	}
	best := -1
	for _, f := range equivFaults {
		for skip := 0; skip < 3; skip++ {
			d, err := rtl.Decode(text)
			if err != nil {
				return err
			}
			at := faultyCell(d, f.do, skip)
			if at == "" {
				break
			}
			if rtl.Validate(d) != nil {
				continue
			}
			if n := firstDifference(e.d, d); n > best {
				best, e.bad = n, d
				e.fault = f.name + " at " + at
			}
		}
	}
	if e.bad != nil {
		return nil
	}
	m := e.d.Module(e.d.Top)
	for i := range len(m.Cells) + len(m.Ports) {
		d, err := rtl.Decode(text)
		if err != nil {
			return err
		}
		name := invert(d, i)
		if name != "" && rtl.Validate(d) == nil &&
			firstDifference(e.d, d) >= 0 {
			e.bad, e.fault = d, "inverted "+name
			return nil
		}
	}
	return errors.New("no fault changes the outputs")
}

// invert inverts what register i of the top loads, or the output
// numbered from after the last cell.
func invert(d *rtl.Design, i int) string {
	m := d.Module(d.Top)
	b := rtl.NewBuilder(d, m)
	n := len(m.Cells)
	if i < n {
		r := m.Cells[i].Reg
		if r == nil || len(r.D) == 0 {
			return ""
		}
		r.D = b.Not(r.D)
		return "input of " + m.Cells[i].Name
	}
	p := m.Ports[i-n]
	if p.Dir != rtl.Out || len(m.Net(p.Net).Assign) == 0 {
		return ""
	}
	s := b.Not(m.Net(p.Net).Assign)
	m.Net(p.Net).Assign = s
	return m.Net(p.Net).Name
}

// injectCPU makes the CPU execute whether or not an instruction has been
// fetched: "or" for the "and" that reads the valid bit in the state that
// waits for one. Random inputs do not get as far as an instruction, so
// here only the proof shows it, and only one that is from any state: the
// CPU starts in another.
func (e *equivDesign) injectCPU(text []byte) error {
	d, err := rtl.Decode(text)
	if err != nil {
		return err
	}
	for _, m := range d.Modules {
		if m.Entity != "neorv32_cpu_control" {
			continue
		}
		in := m.FindNet("frontend_i")
		for i := range m.Cells {
			c := &m.Cells[i]
			// The valid bit is the first field, so the highest.
			if c.Kind == rtl.And && len(c.A) == 1 && in != 0 &&
				c.A[0] == (rtl.Chunk{Net: in, Lo: m.Net(in).Width - 1,
					Width: 1}) {
				c.Kind = rtl.Or
				e.bad = d
				e.fault = "or for and at " + m.Name + ":" + c.Name
				return nil
			}
		}
	}
	return errors.New("the CPU does not wait for an instruction")
}

func faultyCell(d *rtl.Design, do func(*rtl.Cell) bool, skip int) string {
	for _, m := range d.Modules {
		for i := range m.Cells {
			c := m.Cells[i]
			if c.Kind == rtl.NoKind || !do(&c) {
				continue
			}
			if skip > 0 {
				skip--
				// The parts behind pointers have changed too.
				continue
			}
			m.Cells[i] = c
			return m.Name + ":" + c.Name
		}
	}
	return ""
}

// firstDifference returns the bits compared until gate gives a value
// that gold does not allow, -1 if it never does.
func firstDifference(gold, gate *rtl.Design) int {
	n, _, err := rtltest.Refines(gold, gate, 1, 400)
	if err == nil || errors.Is(err, rtltest.ErrClockX) {
		return -1
	}
	return n
}

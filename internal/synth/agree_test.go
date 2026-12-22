package synth_test

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// A project is the source of a test design.
type project struct {
	files []sema.Source
	libs  []config.Library
	// dir holds the data files, if the design reads any.
	dir string
	// generics of the top.
	generics []hier.Override
	lenient  bool
	// survey ignores errors in the files and compares a run up to the
	// first error of the design.
	survey bool
	// prev is an earlier analysis of the files.
	prev *sema.Result
}

// fs is the file system of the design's data files.
func (p project) fs() env.FS {
	if p.dir == "" {
		return nil
	}
	return realenv.New(realenv.Options{Dir: p.dir}).FS
}

// read adds the files at the paths below the repository, as synthesis
// sees them, to p.
func (p *project) read(tb testing.TB, lib string, paths ...string) {
	tb.Helper()
	for _, f := range paths {
		b, err := os.ReadFile(filepath.Join("../..", f))
		if err != nil {
			tb.Fatal(err)
		}
		p.files = append(p.files, sema.Source{Path: f,
			Text: synth.Strip(b)})
		dir := filepath.ToSlash(filepath.Dir(f))
		if lib == "" || slices.ContainsFunc(p.libs,
			func(l config.Library) bool {
				return slices.ContainsFunc(l.Folders,
					func(x config.Folder) bool { return x.Path == dir })
			}) {
			continue
		}
		i := slices.IndexFunc(p.libs,
			func(l config.Library) bool { return l.Name == lib })
		if i < 0 {
			i = len(p.libs)
			p.libs = append(p.libs, config.Library{Name: lib})
		}
		p.libs[i].Folders = append(p.libs[i].Folders,
			config.Folder{Path: dir})
	}
}

func file(text string) project {
	return project{files: []sema.Source{{Path: "top.vhd",
		Text: []byte(text)}}}
}

func analyze(tb testing.TB, p project) *sema.Result {
	tb.Helper()
	cfg := config.Defaults()
	cfg.Standard, cfg.Libraries = "2008", p.libs
	cfg.Lenient = p.lenient
	r := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: p.files, Prev: p.prev})
	for _, d := range r.Diagnostics {
		if d.Severity == diag.Error &&
			(!p.survey || d.Path == "synth_tb.vhd") {
			tb.Fatalf("%s:%d: %s %s", d.Path, d.Line, d.Code, d.Message)
		}
	}
	return r
}

func show(ds []diag.Diagnostic) string {
	var b strings.Builder
	for _, d := range ds {
		fmt.Fprintf(&b, "%s:%d:%d: %s: %s\n", d.Path, d.Line, d.Col,
			d.Code, d.Message)
	}
	return b.String()
}

func (p project) options(top string) synth.Options {
	return synth.Options{Top: top, Generics: p.generics,
		Env: elab.InterpOptions{FS: p.fs()}}
}

// lower returns the valid IR of top.
func (p project) lower(tb testing.TB, top string,
) *rtl.Design {
	tb.Helper()
	r := p.prev
	if r == nil {
		r = analyze(tb, p)
	}
	d, ds := synth.Elaborate(r, p.options(top))
	if d == nil {
		tb.Fatalf("%s: no design\n%s", top, show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		tb.Fatalf("%s: %v\n%s", top, err, rtl.Encode(d))
	}
	return d
}

// A stimulus drives a design with random inputs.
type stimulus struct {
	d      *rtl.Design
	r      *rtltest.Rand
	m      *rtl.Module
	clocks map[string]bool
	resets map[string]string // the active value
}

// controls finds the inputs that are clocks and asynchronous resets.
func (s *stimulus) controls(t testing.TB, flat *rtl.Design) {
	m := flat.Module(flat.Top)
	s.clocks, s.resets = map[string]bool{}, map[string]string{}
	input := map[rtl.NetID]string{}
	for _, p := range m.Ports {
		if p.Dir == rtl.In {
			input[p.Net] = m.Net(p.Net).Name
		}
	}
	var root func(x rtl.Sig, neg bool, depth int) (string, bool)
	driver := map[rtl.NetID]*rtl.Cell{}
	for i := range m.Cells {
		if m.Cells[i].Y != 0 {
			driver[m.Cells[i].Y] = &m.Cells[i]
		}
	}
	root = func(x rtl.Sig, neg bool, depth int) (string, bool) {
		if len(x) != 1 || x[0].Net == 0 || depth > 50 {
			return "", neg
		}
		n := x[0].Net
		if name, ok := input[n]; ok {
			return name, neg
		}
		if c := driver[n]; c != nil && c.Kind == rtl.Not {
			return root(c.A, !neg, depth+1)
		}
		if a := m.Net(n).Assign; a != nil {
			b := a.Slice(x[0].Lo, 1)
			return root(b, neg, depth+1)
		}
		return "", neg
	}
	clock := func(x rtl.Sig) {
		if n, _ := root(x, false, 0); n != "" {
			s.clocks[n] = true
		}
	}
	for id, n := range input {
		// A synchronous reset is an input like others but for its name.
		k := s.d.Type(m.Net(id).Type).Kind
		if x := resetName.FindStringSubmatch(n); x != nil &&
			(k == rtl.LogicType || k == rtl.BitType) {
			s.resets[n] = "1"
			if x[1] != "" {
				s.resets[n] = "0"
			}
		}
	}
	for i := range m.Cells {
		c := &m.Cells[i]
		if r := c.Reg; r != nil {
			clock(r.Clock)
			if r.Reset == rtl.ResetAsync || r.Reset == rtl.ResetLoad {
				n, low := root(r.Rst, r.RstLow, 0)
				s.resets[n] = map[bool]string{false: "1", true: "0"}[low]
			}
		}
		if c.Mem != nil {
			for _, w := range c.Mem.Writes {
				clock(w.Clock)
			}
			for _, r := range c.Mem.Reads {
				clock(r.Clock)
			}
		}
	}
}

func base(name string) string {
	n, _, _ := strings.Cut(name, "$")
	return n
}

// decl is the VHDL subtype of a port of type t.
func (s *stimulus) decl(t *rtl.Type) string {
	switch t.Kind {
	case rtl.LogicType:
		return "ieee.std_logic_1164.std_logic"
	case rtl.IntType:
		return fmt.Sprintf("%s range %d to %d", base(t.Name), t.Low,
			t.High)
	case rtl.ArrayType:
		dir := "to"
		if t.Downto {
			dir = "downto"
		}
		return fmt.Sprintf("%s(%d %s %d)", base(t.Name), t.Left, dir,
			t.Right)
	}
	return base(t.Name)
}

var resetName = regexp.MustCompile("(?i)^(?:a|s|i|.*_)?rst(_?n)?" +
	"(?:_.*)?$")

// value returns a random value of t.
func (s *stimulus) value(t *rtl.Type) string {
	switch t.Kind {
	case rtl.LogicType, rtl.BitType:
		return "'" + strconv.Itoa(s.r.Intn(2)) + "'"
	case rtl.EnumType:
		return fmt.Sprintf("%s'val(%d)", base(t.Name),
			s.r.Intn(len(t.Literals)))
	case rtl.IntType:
		return strconv.FormatInt(t.Low+int64(s.r.Uint64()%
			uint64(t.High-t.Low+1)), 10)
	case rtl.ArrayType:
		el := s.d.Type(t.Elem)
		if el.Kind == rtl.LogicType || el.Kind == rtl.BitType {
			var b strings.Builder
			mode := s.r.Intn(6)
			for i := range t.Elems() {
				c := s.r.Intn(2)
				switch mode {
				case 0:
					c = 0
				case 1:
					c = 1
				case 2:
					if i < t.Elems()-3 {
						c = 0
					}
				}
				b.WriteString(strconv.Itoa(c))
			}
			return `"` + b.String() + `"`
		}
		var vs []string
		for i := range t.Elems() {
			at := t.Left + i
			if t.Downto {
				at = t.Left - i
			}
			vs = append(vs, fmt.Sprintf("%d => %s", at, s.value(el)))
		}
		return "(" + strings.Join(vs, ", ") + ")"
	}
	var vs []string
	for _, f := range t.Fields {
		vs = append(vs, f.Name+" => "+s.value(s.d.Type(f.Type)))
	}
	return "(" + strings.Join(vs, ", ") + ")"
}

// testbench returns the text of an entity synth_tb that drives d's top
// for n clock cycles.
func testbench(
	t testing.TB,
	p project,
	d *rtl.Design,
	seed uint64,
	n int,
) string {
	flat, err := rtl.Flatten(d, d.Top, 1<<22)
	if err != nil {
		t.Fatal(err)
	}
	s := &stimulus{d: d, r: rtltest.NewRand(seed), m: d.Module(d.Top)}
	s.controls(t, flat)
	var b strings.Builder
	libs := map[string]bool{"ieee": true, s.m.Library: true}
	for _, x := range d.Types {
		if l, _, ok := strings.Cut(x.Name, "."); ok {
			libs[l] = true
		}
	}
	delete(libs, "std")
	delete(libs, "work")
	for _, l := range slices.Sorted(maps.Keys(libs)) {
		fmt.Fprintf(&b, "library %s;\n", l)
	}
	b.WriteString("use ieee.std_logic_1164.all;\n" +
		"entity synth_tb is end entity;\n" +
		"architecture a of synth_tb is\n")
	var ports, drive []rtl.Net
	for _, p := range s.m.Ports {
		x := *s.m.Net(p.Net)
		ty := d.Type(x.Type)
		init := ""
		if p.Dir == rtl.In {
			drive = append(drive, x)
			switch {
			case s.clocks[x.Name]:
				init = " := '0'"
			case seed%2 == 0: // else 'U' until the first cycle
				init = " := " + s.value(ty)
			}
		}
		ports = append(ports, x)
		fmt.Fprintf(&b, "  signal %s : %s%s;\n", x.Name, s.decl(ty), init)
	}
	fmt.Fprintf(&b, "begin\n  dut : entity %s.%s", s.m.Library,
		s.m.Entity)
	if s.m.Arch != "" {
		fmt.Fprintf(&b, "(%s)", s.m.Arch)
	}
	for i, g := range p.generics {
		sep := ","
		if i == 0 {
			sep = " generic map ("
		}
		fmt.Fprintf(&b, "%s\n    %s => %s", sep, g.Name, g.Value)
	}
	if len(p.generics) > 0 {
		b.WriteString(")")
	}
	for i, x := range ports {
		sep := ","
		if i == 0 {
			sep = " port map ("
		}
		fmt.Fprintf(&b, "%s\n    %s => %s", sep, x.Name, x.Name)
	}
	if len(ports) > 0 {
		b.WriteString(")")
	}
	b.WriteString(";\n  process\n  begin\n    wait for 5 ns;\n")
	clocks := slices.Sorted(maps.Keys(s.clocks))
	for i := range n {
		for _, x := range drive {
			ty := d.Type(x.Type)
			v := ""
			act, isRst := s.resets[x.Name]
			switch {
			case s.clocks[x.Name]:
				continue
			case isRst:
				v = "'" + act + "'"
				if i >= 2 && !s.r.Bool(24) {
					v = "'" + strconv.Itoa(1-int(act[0]-'0')) + "'"
				}
			case i > 0 && s.r.Bool(4):
				continue
			default:
				v = s.value(ty)
			}
			fmt.Fprintf(&b, "    %s <= %s;\n", x.Name, v)
		}
		b.WriteString("    wait for 5 ns;\n")
		for _, level := range []string{"1", "0"} {
			for _, c := range clocks {
				if len(clocks) > 1 && s.r.Bool(3) {
					continue
				}
				fmt.Fprintf(&b, "    %s <= '%s'; wait for 5 ns;\n", c,
					level)
			}
		}
	}
	b.WriteString("    wait;\n  end process;\nend architecture;\n")
	return b.String()
}

// warmUp is the time by which a design has left its reset: values that
// only the simulator knows are accepted until then.
const warmUp trace.Time = 45_000_000

// agree simulates d's top with random inputs and replays the run on the
// IR.
func agree(t testing.TB, p project, d *rtl.Design, seed uint64,
	n int, warm trace.Time,
) (*rtl.Agreement, error) {
	t.Helper()
	tr := record(t, p, d, seed, n)
	return replay(tr, d, warm)
}

func record(t testing.TB, p project, d *rtl.Design, seed uint64,
	n int,
) *trace.Trace {
	t.Helper()
	return simulate(t, p, testbench(t, p, d, seed, n))
}

// simulate runs the testbench synth_tb of the text tb.
func simulate(t testing.TB, p project, tb string) *trace.Trace {
	t.Helper()
	p.files = append(slices.Clone(p.files), sema.Source{
		Path: "synth_tb.vhd", Text: []byte(tb)})
	cfg := config.Defaults()
	cfg.Standard = "2008"
	cfg.Simulation.StopLevel = "failure"
	r := simrun.Run(simrun.Options{Result: analyze(t, p),
		Sim: cfg.Simulation, Testbench: "synth_tb",
		Env: simrun.Env{FS: p.fs()}})
	if r.Trace == nil || r.Status != sim.Quiet && !p.survey {
		t.Fatalf("%v: %s\n%s", r.Status,
			show(r.Diagnostics), tb)
	}
	if r.Status != sim.Quiet {
		t.Logf("%v: %s", r.Status, show(r.Diagnostics))
	}
	if c := r.Trace.Changes; r.Status != sim.Quiet && len(c) > 0 {
		// The run stopped within its last step.
		last := c[len(c)-1].Time
		r.Trace.Changes = slices.DeleteFunc(c,
			func(x trace.Change) bool { return x.Time == last })
	}
	return r.Trace
}

func replay(tr *trace.Trace, d *rtl.Design, warm trace.Time) (
	*rtl.Agreement, error,
) {
	p, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		return nil, err
	}
	a := &rtl.Agreement{Keep: 5}
	for i, s := range trace.Settle(tr) {
		if s.Time < warm {
			a.UnknownUntil = i + 1
		}
	}
	if err := rtltest.Replay(tr, "synth_tb.dut", p, a); err != nil {
		return a, err
	}
	return a, nil
}

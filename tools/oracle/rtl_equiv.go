package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/export"
)

// The equiv target of the rtl section proves with SymbiYosys, on the
// harness export.SBY writes, that GoHard's netlist refines the one GHDL
// (yosys -m ghdl) makes of the same VHDL. It also records the check the
// other way round, and one with a fault put into GoHard's design, which
// must fail: a harness that cannot fail proves nothing.

const rtlExamples = "internal/rtl/testdata"

// equivDesigns are the example designs with one fault for each.
var equivDesigns = []struct {
	name  string
	fault func(m *rtl.Module)
}{
	{"counter", func(m *rtl.Module) { // counts by 2
		onCell(m, rtl.Add, func(c *rtl.Cell) { c.B = rtl.C("0010") })
	}},
	{"fsm", func(m *rtl.Module) { // busy while done
		onCell(m, rtl.Eq, func(c *rtl.Cell) {
			if c.Scope == "" {
				c.B = rtl.C("10")
			}
		})
	}},
	{"ram", func(m *rtl.Module) { // new data on a collision
		onCell(m, rtl.Mem, func(c *rtl.Cell) {
			x := *c.Mem
			x.Reads = slices.Clone(x.Reads)
			x.Reads[0].Collide = []rtl.Collision{rtl.ReadNew}
			c.Mem = &x
		})
	}},
}

// assumeFalse adds the assumption that never holds, with which any proof
// that takes it into account succeeds.
func assumeFalse(d *rtl.Design) {
	m := d.Module(d.Top)
	rtl.NewBuilder(d, m).Property(rtl.Assume, "never", rtl.C("0"),
		rtl.C("1"))
}

// otherClock clocks everything by another input than the clock, which
// sby does not notice by itself.
func otherClock(d *rtl.Design) {
	m := d.Module(d.Top)
	clk := m.FindNet("clk")
	var to rtl.Sig
	for _, p := range m.Ports {
		if p.Dir == rtl.In && p.Net != clk && m.Net(p.Net).Width == 1 {
			to = m.Sig(p.Net)
		}
	}
	for i := range m.Cells {
		if x := m.Cells[i].Reg; x != nil {
			x.Clock = to
		}
		if x := m.Cells[i].Mem; x != nil {
			for k := range x.Reads {
				if len(x.Reads[k].Clock) > 0 {
					x.Reads[k].Clock = to
				}
			}
			for k := range x.Writes {
				x.Writes[k].Clock = to
			}
		}
	}
}

// portFaults change a port of the netlist but not what it does. Yosys
// would leave out or fit such a port without a word.
var portFaults = []struct {
	name  string
	fault func(d *rtl.Design, m *rtl.Module)
}{
	{"extraport", func(d *rtl.Design, m *rtl.Module) {
		b := rtl.NewBuilder(d, m)
		b.Assign(b.Port("spare", rtl.Out, 1), rtl.C("0"))
	}},
	{"wideport", func(_ *rtl.Design, m *rtl.Module) {
		i := slices.IndexFunc(m.Ports, func(p rtl.Port) bool {
			return p.Dir == rtl.Out
		})
		old := m.Ports[i].Net
		n := rtl.Net{Name: m.Net(old).Name, Width: m.Net(old).Width + 1,
			Assign: rtl.Cat(rtl.C("0"), m.Sig(old))}
		m.Net(old).Name = "narrow"
		m.Ports[i].Net = m.AddNet(n)
	}},
	{"portdir", func(_ *rtl.Design, m *rtl.Module) {
		for i, p := range m.Ports {
			if p.Dir == rtl.In && p.Net != m.FindNet("clk") &&
				m.Net(p.Net).Width == 1 {
				m.Ports[i].Dir = rtl.Out
				return
			}
		}
	}},
}

func onCell(m *rtl.Module, k rtl.Kind, f func(c *rtl.Cell)) {
	for i := range m.Cells {
		if m.Cells[i].Kind == k {
			f(&m.Cells[i])
		}
	}
}

// equivRun is one proof.
type equivRun struct {
	name  string
	want  string // the verdict it must have, "" for any
	files []namedFile
	// refused: the list of rtl_allow.go must refuse a side, see proofRun.
	refused bool
	// checks is the hash of checkSources.
	checks string
}

type namedFile struct {
	name string
	data []byte
}

func readExample(x *ctx, name string) (*rtl.Design, []byte, error) {
	b, err := readRepo(x.root, path.Join(rtlExamples, name+".rtl"))
	if err != nil {
		return nil, nil, err
	}
	d, err := rtl.Decode(b)
	if err != nil {
		return nil, nil, err
	}
	src, err := readRepo(x.root, path.Join(rtlExamples, name+".vhd"))
	return d, src, err
}

// equivRuns builds the harnesses. They read ghdl.il, which only the
// recording makes.
func equivRuns(x *ctx) ([]equivRun, error) {
	var out []equivRun
	for _, e := range equivDesigns {
		d, src, err := readExample(x, e.name)
		if err != nil {
			return nil, err
		}
		good, err := export.RTLIL(d, export.Options{})
		if err != nil {
			return nil, err
		}
		e.fault(d.Module(d.Top))
		bad, err := export.RTLIL(d, export.Options{})
		if err != nil {
			return nil, err
		}
		assumeFalse(d)
		assumed, err := export.RTLIL(d, export.Options{})
		if err != nil {
			return nil, err
		}
		if d, _, err = readExample(x, e.name); err != nil {
			return nil, err
		}
		otherClock(d)
		clocked, err := export.RTLIL(d, export.Options{})
		if err != nil {
			return nil, err
		}
		if bytes.Equal(good, bad) || bytes.Equal(good, clocked) {
			return nil, fmt.Errorf("%s: the fault changes nothing", e.name)
		}
		var ports [][]byte
		for _, f := range portFaults {
			if d, _, err = readExample(x, e.name); err != nil {
				return nil, err
			}
			f.fault(d, d.Module(d.Top))
			b, err := export.RTLIL(d, export.Options{})
			if err != nil {
				return nil, fmt.Errorf("%s: %w", f.name, err)
			}
			ports = append(ports, b)
		}
		if d, _, err = readExample(x, e.name); err != nil {
			return nil, err
		}
		ghdl := export.EquivSide{Read: []string{"read_rtlil ghdl.il"}}
		ours := export.EquivSide{Read: []string{"read_rtlil gohard.il"}}
		files := []string{"ghdl.il", "gohard.il"}
		type variant struct {
			name, want string
			eq         export.Equiv
			ours       []byte
		}
		variants := []variant{
			{"ghdl>gohard", "PASS", export.Equiv{
				Gold: ghdl, Gate: ours, Files: files}, good},
			{"ghdl>gohard/instants", "PASS", export.Equiv{
				Gold: ghdl, Gate: ours, Files: files,
				MultiClock: true}, good},
			{"ghdl>fault", "FAIL", export.Equiv{
				Gold: ghdl, Gate: ours, Files: files}, bad},
			{"ghdl>fault+assume", "FAIL", export.Equiv{
				Gold: ghdl, Gate: ours, Files: files}, assumed},
			{"ghdl>otherclock", "ERROR", export.Equiv{
				Gold: ghdl, Gate: ours, Files: files}, clocked},
			{"gohard>ghdl", "", export.Equiv{
				Gold: ours, Gate: ghdl, Files: files}, good},
		}
		for i, f := range portFaults {
			variants = append(variants, variant{"ghdl>" + f.name, "ERROR",
				export.Equiv{Gold: ghdl, Gate: ours, Files: files},
				ports[i]})
		}
		for _, v := range variants {
			sby, err := export.SBY(d, v.eq)
			if err != nil {
				return nil, err
			}
			out = append(out, equivRun{
				name: e.name + " " + v.name, want: v.want,
				files: []namedFile{
					{e.name + ".vhd", src}, {"gohard.il", v.ours},
					{"run.sby", sby},
				},
			})
		}
	}
	return withChecks(x, out)
}

func (r equivRun) hash() string {
	h := sha256.New()
	if r.checks != "" {
		fmt.Fprintf(h, "checks %s\n", r.checks)
	}
	for _, f := range r.files {
		fmt.Fprintf(h, "%s %d\n", f.name, len(f.data))
		h.Write(f.data)
	}
	return hex.EncodeToString(h.Sum(nil))
}

func recordEquiv(x *ctx, tl *toolset) ([]byte, error) {
	runs, err := equivRuns(x)
	if err != nil {
		return nil, err
	}
	return recordProofs(runs, tl, false)
}

// recordProofs runs the proofs. strict holds what they read to the list of
// rtl_allow.go, and refuses a z, which Yosys may take for any value.
func recordProofs(runs []equivRun, tl *toolset, strict bool) ([]byte,
	error) {
	yosys, err := tl.get("yosys")
	if err != nil {
		return nil, err
	}
	sby, err := tl.get("sby")
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	fmt.Fprintf(&b, "# yosys %s, sby %s\n# design, gold>gate, sha256, "+
		"verdict\n", yosys.version, sby.version)
	for _, r := range runs {
		var list *proofRun
		if strict {
			list = &proofRun{refused: r.refused}
		}
		verdict, err := proveEquiv(r, yosys, sby, list)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", r.name, err)
		}
		if r.want != "" && verdict != r.want {
			return nil, fmt.Errorf("%s: %s, want %s", r.name, verdict,
				r.want)
		}
		fmt.Fprintln(&b, r.name, r.hash(), verdict)
	}
	return b.Bytes(), nil
}

// proveEquiv runs a proof. With a list, it holds the sides to that.
func proveEquiv(r equivRun, yosys, sby *tool, list *proofRun) (string,
	error) {
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return "", err
	}
	defer w.close()
	for _, f := range r.files {
		if err := os.WriteFile(filepath.Join(w.dir, f.name), f.data,
			0o644); err != nil {
			return "", err
		}
	}
	top, _, _ := strings.Cut(r.files[0].name, ".")
	then := ""
	if list != nil { // it reads memories as one cell
		then = "; memory_collect"
	}
	out, code, err := yosys.run(w.dir, "-m", "ghdl", "-q", "-p",
		"ghdl --std=08 "+r.files[0].name+" -e "+top+then+
			"; write_rtlil ghdl.il")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("ghdl: %s", tail(out))
	}
	for _, n := range []string{"ghdl.il", "gohard.il", "good.json"} {
		if err := noHighZ(w.dir, n); list != nil && err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if p := list; p != nil {
		p.dir = w.dir
		for _, f := range [][2]string{{" ghdl", "ghdl.il"},
			{" ir", "gohard.il"}, {" netlist", "good.json"}} {
			if err := p.side(top+f[0], f[1]); err != nil &&
				!errors.Is(err, os.ErrNotExist) {
				return "", err
			}
		}
		if r.refused != (p.why != "") {
			return "", errors.New("the list of rtl_allow.go refuses " +
				"nothing")
		}
	}
	out, _, err = sby.run(w.dir, "-f", "run.sby")
	if err != nil {
		return "", err
	}
	_, rest, ok := strings.Cut(out, "DONE (")
	verdict, _, _ := strings.Cut(rest, ",")
	// A harness may stop only where it must.
	stopped := verdict == "ERROR" && r.want == verdict &&
		strings.Contains(out, "Assertion failed: selection ")
	if !ok || verdict != "PASS" && verdict != "FAIL" && !stopped {
		return "", fmt.Errorf("sby: %s", tail(out))
	}
	return verdict, nil
}

func checkEquiv(x *ctx, data []byte) []string {
	runs, err := equivRuns(x)
	if err != nil {
		return []string{err.Error()}
	}
	return checkProofs(runs, data)
}

func checkProofs(runs []equivRun, data []byte) []string {
	lines := recordedLines(data)
	if len(lines) != len(runs) {
		return []string{fmt.Sprintf("%d proofs recorded, want %d: %s rtl",
			len(lines), len(runs), rerun)}
	}
	var probs []string
	for i, r := range runs {
		verdict, ok := strings.CutPrefix(lines[i], r.name+" "+r.hash()+" ")
		if !ok || r.want != "" && verdict != r.want {
			probs = append(probs, fmt.Sprintf("%s: the recording is of "+
				"another harness: %s rtl", r.name, rerun))
		}
	}
	return probs
}

// recordedLines returns the lines of a recording without its comments.
func recordedLines(data []byte) []string {
	var out []string
	for l := range strings.SplitSeq(string(data), "\n") {
		if l != "" && l[0] != '#' {
			out = append(out, l)
		}
	}
	return out
}

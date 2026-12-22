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

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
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
		if d, _, err = readExample(x, e.name); err != nil {
			return nil, err
		}
		ghdl := export.EquivSide{Read: []string{"read_rtlil ghdl.il"}}
		ours := export.EquivSide{Read: []string{"read_rtlil gohard.il"}}
		files := []string{"ghdl.il", "gohard.il"}
		for _, v := range []struct {
			name, want string
			eq         export.Equiv
			ours       []byte
		}{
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
		} {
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
	return out, nil
}

func (r equivRun) hash() string {
	h := sha256.New()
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

// recordProofs runs the proofs. strict refuses a z in what they read,
// which Yosys may take for any value.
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
		verdict, err := proveEquiv(r, yosys, sby, strict)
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

func proveEquiv(r equivRun, yosys, sby *tool, strict bool) (string,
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
	out, code, err := yosys.run(w.dir, "-m", "ghdl", "-q", "-p",
		"ghdl --std=08 "+r.files[0].name+" -e "+top+
			"; write_rtlil ghdl.il")
	if err != nil {
		return "", err
	}
	if code != 0 {
		return "", fmt.Errorf("ghdl: %s", tail(out))
	}
	for _, n := range []string{"ghdl.il", "gohard.il", "good.json"} {
		if err := noHighZ(w.dir, n); strict && err != nil &&
			!errors.Is(err, os.ErrNotExist) {
			return "", err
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
		strings.Contains(out, "Assertion failed: selection is not empty")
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

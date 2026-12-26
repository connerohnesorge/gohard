package synth_test

import (
	"bytes"
	"flag"
	"fmt"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v3/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

var update = flag.Bool("update", false, "rewrite the IR goldens "+
	"testdata/synth/<name>/gohard.ir")

// Every design runs in a pull request too; only seeds are left to the
// nightly job (scripts/ci/synth-seeds.sh).
var seeds = flag.Uint64("synth.seeds", 2, "random runs of each corpus "+
	"design; half as many NEORV32 programs, 25 times as many random "+
	"designs; nightly: 16")

const corpusDir = "testdata/synth"

const notHardware = "synth/unsupported: not synthesizable: "

// rejects are the corpus designs that are no hardware: the first
// diagnostic of each, at the statement to blame.
var rejects = map[string]string{
	"access-type": "16:5: " + notHardware +
		"p: an access, file or protected value",
	"comb-loop": "25:3: " +
		"synth/comb-loop: combinational loop through q, y",
	"dynamic-loop": "19:5: " + notHardware +
		"a loop whose number of iterations depends on a signal",
	"edge-else": "16:8: " + notHardware +
		"logic for the case that there is no clock edge",
	"edge-else-when": "15:15: " + notHardware +
		"logic for the case that there is no clock edge",
	"edge-stable": "17:8: " + notHardware +
		"the signal attribute 'stable",
	"external-name": "19:8: " + notHardware +
		"an external name",
	"file-io": "15:5: " + notHardware +
		"a file",
	"file-io-binary": "15:5: " + notHardware +
		"a file",
	"force": "19:7: " + notHardware +
		"force and release",
	"guarded-block": "16:5: " + notHardware +
		"guarded signal assignments",
	"guarded-signal": "18:5: " + notHardware +
		"guarded signal assignments",
	"history-attr": "13:17: " + notHardware +
		"the signal attribute 'last_value",
	"multi-driver": "17:3: " +
		"synth/multi-driver: q has more than one driver",
	"multi-waveform": "16:7: " + notHardware +
		"a waveform of several elements",
	"real-signal": "7:5: " + notHardware +
		"a real number that is not a constant",
	"shared-variable": "36:9: " + notHardware +
		"a shared variable that is no memory accessed at clock " +
		"edges",
	"sim-control": "17:9: " + notHardware +
		"the procedure FINISH, which only runs in a simulation",
	"time-now": "12:3: " + notHardware +
		"a physical value that is not a constant",
	"two-edges": "17:7: " + notHardware +
		"logic at two different clock edges",
	"wait-for": "15:5: " + notHardware +
		"a wait statement other than one wait until a clock edge " +
		"at the start of the process",
	"wait-forms": "19:5: " + notHardware +
		"a wait statement other than one wait until a clock edge " +
		"at the start of the process",
}

// warns are the warnings of accepted designs.
var warns = map[string]string{
	"latch": "18:7: synth/latch: latch for q: " + notEvery,
	"latches": "20:7: synth/latch: latch for lat: " + notEvery +
		"\n27:7: synth/latch: latch for latrst: " + notEvery +
		"\n35:5: synth/latch: latch for part: " + notEvery,
	"after-delay": "18:7: synth/delay-ignored: " + noDelay +
		"\n22:3: synth/delay-ignored: " + noDelay,
	"postponed": "17:5: synth/delay-ignored: " + noDelay,
	"registers-ok": "24:10: synth/reset-mismatch: the initial value of " +
		"c is not its reset value" +
		"\n94:14: synth/initial-value: _p7.v" + noReset,
	"read-address-ok": "25:14: synth/initial-value: a2" + noReset +
		"\n25:22: synth/initial-value: a4" + noReset,
	"sensitivity": "17:16: synth/sensitivity-list: the sensitivity " +
		"list omits b: a simulation keeps the old result, the hardware " +
		"does not",
	"fsm-encoding": "21:38: synth/bad-encoding: the attribute " +
		"fsm_encoding of wrong is ignored: \"sequential\" is none of " +
		"none, user, one-hot, binary and auto: auto is used" +
		"\n23:10: synth/bad-encoding: the attribute enum_encoding of " +
		"short is ignored: it has 2 codes for 3 literals",
	"fsm-states": "19:10: synth/reset-mismatch: the initial value of " +
		"start is not its reset value" +
		"\n17:31: synth/unreachable-state: the state never of state is " +
		"never reached" +
		"\n17:38: synth/dead-end-state: the state failure of state is " +
		"never left",
}

const (
	notEvery = "it is not assigned on every path"
	noReset  = " has no reset, so its initial value matters after one"
	noDelay  = "synthesis ignores the delay of this assignment"
)

// differs are the accepted designs whose simulation is not what the
// hardware does, with the reason: they lower, and must not agree.
var differs = map[string]string{
	"after-delay": "a delay",
	"postponed":   "a delay",
	"sensitivity": "an incomplete sensitivity list",
}

// corpus returns the names of the corpus designs.
func corpus(t testing.TB) []string {
	t.Helper()
	fs, err := filepath.Glob("../../" + corpusDir + "/*/top.vhd")
	if err != nil || len(fs) < 40 {
		t.Fatalf("%d corpus designs, %v", len(fs), err)
	}
	var out []string
	for _, f := range fs {
		out = append(out, path.Base(filepath.ToSlash(filepath.Dir(f))))
	}
	return out
}

func corpusProject(t testing.TB, name string) project {
	t.Helper()
	var p project
	p.read(t, "", corpusDir+"/"+name+"/top.vhd")
	p.dir = filepath.Join("../..", corpusDir, name)
	// The VHDL-93 form of a shared variable.
	p.lenient = strings.HasPrefix(name, "shared-")
	return p
}

// place formats a diagnostic of a one-file design.
func place(d diag.Diagnostic) string {
	return fmt.Sprintf("%d:%d: %s: %s", d.Line, d.Col, d.Code, d.Message)
}

// TestCorpus lowers every corpus design: the rejected ones with the
// diagnostic of rejects, the others to the committed IR, which agrees
// with the simulator (docs/semantics.md) under random stimuli.
func TestCorpus(t *testing.T) {
	for _, name := range corpus(t) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			p := corpusProject(t, name)
			d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
			var errs, ws []string
			for _, g := range ds {
				if g.Severity == diag.Error {
					errs = append(errs, place(g))
				} else {
					ws = append(ws, place(g))
				}
			}
			if want := rejects[name]; want != "" || d == nil {
				if d != nil || len(errs) == 0 || errs[0] != want {
					t.Fatalf("got %q, want %q", errs, want)
				}
				return
			}
			if got := strings.Join(ws, "\n"); got != warns[name] {
				t.Errorf("warnings %q, want %q", got, warns[name])
			}
			if err := rtl.Validate(d); err != nil {
				t.Fatal(err)
			}
			golden(t, name, d)
			located(t, d)
			equal, wrong := int64(0), int64(0)
			for seed := range *seeds {
				a, err := agree(t, p, d, seed, 150, warmUp)
				if err != nil {
					t.Fatalf("seed %d: %v", seed, err)
				}
				equal += int64(a.Counts[rtl.Equal])
				wrong += int64(a.Counts[rtl.Mismatch])
				if err := a.Err(); err != nil && differs[name] == "" {
					t.Errorf("seed %d: %v", seed, err)
				}
			}
			if equal == 0 {
				t.Error("no value was defined in both")
			}
			if differs[name] != "" && wrong == 0 {
				t.Errorf("agrees in spite of %s", differs[name])
			}
		})
	}
	for name := range maps.Keys(rejects) {
		if !slices.Contains(corpus(t), name) {
			t.Errorf("no corpus design %s", name)
		}
	}
}

// located checks that every cell and named net has a source span.
func located(t *testing.T, d *rtl.Design) {
	t.Helper()
	for _, m := range d.Modules {
		for _, c := range m.Cells {
			if c.Name != "" && len(c.Srcs) == 0 {
				t.Errorf("%s: cell %s has no source span", m.Name, c.Name)
			}
		}
		for _, n := range m.Nets {
			if n.Name != "" && n.Name[0] != '$' && len(n.Srcs) == 0 {
				t.Errorf("%s: net %s has no source span", m.Name, n.Name)
			}
		}
	}
}

func golden(t *testing.T, name string, d *rtl.Design) {
	t.Helper()
	f := filepath.Join("../..", corpusDir, name, "gohard.ir")
	got := rtl.Encode(d)
	if *update {
		if err := os.WriteFile(f, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(f)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is out of date (run go test ./internal/synth "+
			"-run Corpus -update and review the diff); got:\n%s", f, got)
	}
}

// A mutant changes one cell of a module and reports whether it applies.
type mutant struct {
	name string
	do   func(m *rtl.Module, c *rtl.Cell) bool
}

func swapKind(from, to rtl.Kind) mutant {
	return mutant{from.String() + " to " + to.String(),
		func(_ *rtl.Module, c *rtl.Cell) bool {
			ok := c.Kind == from
			if ok {
				c.Kind = to
			}
			return ok
		}}
}

func ofReg(name string, f func(r *rtl.Reg) bool) mutant {
	return mutant{name, func(_ *rtl.Module, c *rtl.Cell) bool {
		return c.Reg != nil && c.Kind == rtl.Dff && f(c.Reg)
	}}
}

func ofRead(name string, f func(r *rtl.ReadPort) bool) mutant {
	return mutant{name, func(_ *rtl.Module, c *rtl.Cell) bool {
		return c.Mem != nil && len(c.Mem.Reads) > 0 &&
			len(c.Mem.Reads[0].Clock) > 0 && f(&c.Mem.Reads[0])
	}}
}

func flip(c rtl.Const) rtl.Const {
	return rtl.Const(strings.Map(func(r rune) rune {
		switch r {
		case '0':
			return '1'
		case '1':
			return '0'
		}
		return r
	}, string(c)))
}

var mutants = []mutant{
	swapKind(rtl.Add, rtl.Sub),
	swapKind(rtl.And, rtl.Or),
	swapKind(rtl.Xor, rtl.Or),
	swapKind(rtl.Eq, rtl.Ne),
	{"mux arms", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Kind != rtl.Mux {
			return false
		}
		c.A, c.B = c.B, c.A
		return true
	}},
	{"mul operand", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Kind != rtl.Mul {
			return false
		}
		c.A = append(rtl.C("0"), c.A.Slice(1, c.A.Width()-1)...)
		return true
	}},
	{"lt operands", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Kind != rtl.Lt {
			return false
		}
		c.A, c.B = c.B, c.A
		return true
	}},
	ofReg("clock edge", func(r *rtl.Reg) bool {
		r.ClockNeg = !r.ClockNeg
		return true
	}),
	ofReg("no enable", func(r *rtl.Reg) bool {
		ok := len(r.En) > 0
		r.En = nil
		return ok
	}),
	ofReg("reset value", func(r *rtl.Reg) bool {
		if r.Reset == rtl.ResetNone || r.Value == "" {
			return false
		}
		r.Value = flip(r.Value)
		if r.InitFrom == rtl.InitReset {
			r.Init = r.Value
		}
		return true
	}),
	ofReg("reset level", func(r *rtl.Reg) bool {
		r.RstLow = !r.RstLow
		return r.Reset != rtl.ResetNone
	}),
	ofRead("read during write", func(r *rtl.ReadPort) bool {
		for i, c := range r.Collide {
			r.Collide[i] = map[rtl.Collision]rtl.Collision{
				rtl.ReadOld: rtl.ReadNew, rtl.ReadNew: rtl.ReadOld}[c]
		}
		return len(r.Collide) > 0
	}),
	ofRead("read clock", func(r *rtl.ReadPort) bool {
		r.ClockNeg = !r.ClockNeg
		return true
	}),
	{"write enable", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Mem == nil || len(c.Mem.Writes) == 0 {
			return false
		}
		w := &c.Mem.Writes[0]
		w.En = rtl.C(
			rtl.Const(strings.Repeat("1", len(c.Mem.Writes[0].Data.Bits()))),
		)
		return true
	}},
	{"write address", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Mem == nil || len(c.Mem.Writes) == 0 ||
			len(c.Mem.Reads) == 0 {
			return false
		}
		c.Mem.Writes[0].Addr = c.Mem.Reads[0].Addr
		return true
	}},
	{"memory contents", func(_ *rtl.Module, c *rtl.Cell) bool {
		if c.Mem == nil || len(c.Mem.Init) == 0 {
			return false
		}
		for i := range c.Mem.Init {
			c.Mem.Init[i].Data = flip(c.Mem.Init[i].Data)
		}
		return true
	}},
}

// TestGate proves that the agreement check can fail: each mutant of the
// IR of a corpus design must disagree with the simulation somewhere.
func TestGate(t *testing.T) {
	type run struct {
		d  *rtl.Design
		tr []*trace.Trace
	}
	var runs []run
	for _, n := range []string{"operators", "registers-ok",
		"memories-ok", "fsm-ok"} {
		p := corpusProject(t, n)
		// Decoded, the design has no removed cells.
		d, err := rtl.Decode(rtl.Encode(p.lower(t, "top")))
		if err != nil {
			t.Fatal(err)
		}
		r := run{d: d}
		for seed := range uint64(2) {
			r.tr = append(r.tr, record(t, p, r.d, seed, 150))
		}
		runs = append(runs, r)
	}
	for _, mu := range mutants {
		t.Run(mu.name, func(t *testing.T) {
			made, killed := 0, 0
			for _, r := range runs {
				text := rtl.Encode(r.d)
				cells := r.d.Module(r.d.Top).Cells
				for i := 1; i < len(cells); i++ {
					d, err := rtl.Decode(text)
					if err != nil {
						t.Fatal(err)
					}
					m := d.Module(d.Top)
					if !mu.do(m, &m.Cells[i]) || rtl.Validate(d) != nil {
						continue
					}
					made++
					for _, tr := range r.tr {
						a, err := replay(tr, d, warmUp)
						if err != nil || a.Err() != nil {
							killed++
							break
						}
					}
				}
			}
			t.Logf("%d of %d mutants disagree", killed, made)
			// A change of one word of an array shows only if the word
			// is read in time.
			if made == 0 || killed*3 < made*2 {
				t.Errorf("only %d of %d mutants disagree", killed, made)
			}
		})
	}
}

// The evaluator's compile step and Replay report a design without
// anything to compare, so TestCorpus cannot pass by comparing nothing.
func TestGateComparesNothing(t *testing.T) {
	p := corpusProject(t, "fsm-ok")
	d := p.lower(t, "top")
	prog, err := cycle.Compile(d, d.Top, cycle.Options{})
	if err != nil {
		t.Fatal(err)
	}
	a := &rtl.Agreement{}
	if err := rtltest.Replay(record(t, p, d, 0, 5), "synth_tb.nope",
		prog, a); err == nil && a.Err() == nil {
		t.Error("the replay of an instance that is not there agrees")
	}
}

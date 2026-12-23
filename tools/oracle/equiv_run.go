package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
)

// equivGaps lists by hand the designs whose verdict is differs or
// undecided, each with the reason.
const equivGaps = "gaps.txt"

// equivBase are the steps that the bounded check of an induction takes:
// the state after power-up, and one clock edge more.
const equivBase = 2

var equivSection = &section{
	name: "equiv",
	targets: func(x *ctx) ([]target, error) {
		cs, err := equivCases(x)
		if err != nil {
			return nil, err
		}
		var ts []target
		for _, c := range cs {
			ts = append(ts, target{
				Ref: entryRef{List: "equiv", Name: c.name},
				Dir: equivDir, Files: []string{c.name + ".txt"},
			})
		}
		return ts, nil
	},
	record: func(x *ctx, tl *toolset, t target) ([]goldenFile, error) {
		e, err := equivTarget(x, t)
		if err != nil {
			return nil, err
		}
		b, err := e.record(x, tl)
		return []goldenFile{{Name: t.Files[0], Data: b}}, err
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		e, err := equivTarget(x, t)
		if err != nil {
			return []string{err.Error()}
		}
		gaps, err := equivReasons(x)
		if err != nil {
			return []string{err.Error()}
		}
		return e.check(parseEquiv(golden[0].Data), gaps[e.name])
	},
}

func equivTarget(x *ctx, t target) (*equivDesign, error) {
	cs, err := equivCases(x)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(cs, func(c equivCase) bool {
		return c.name == t.Ref.Name
	})
	if i < 0 {
		return nil, fmt.Errorf("no design %s", t.Ref.Name)
	}
	return loadEquiv(x, cs[i])
}

// equivReasons reads gaps.txt: a design, its verdict and the reason a line.
func equivReasons(x *ctx) (map[string][2]string, error) {
	b, err := readRepo(x.root, equivDir+"/"+equivGaps)
	if err != nil {
		return nil, err
	}
	cs, err := equivCases(x)
	if err != nil {
		return nil, err
	}
	out := map[string][2]string{}
	for _, l := range recordedLines(b) {
		f := strings.SplitN(l, " ", 3)
		if len(f) < 3 || out[f[0]][0] != "" || !slices.ContainsFunc(cs,
			func(c equivCase) bool { return c.name == f[0] }) {
			return nil, fmt.Errorf("%s: bad line %q", equivGaps, l)
		}
		out[f[0]] = [2]string{f[1], f[2]}
	}
	return out, nil
}

// equivResult is a recording: one "key value" a line.
type equivResult struct {
	verdict string
	fault   string   // what became of the faulty netlist
	harness string   // sha256
	uncut   []string // registers without a counterpart in GHDL's netlist
	gohard  string   // the error of a rejected design
	ghdl    string   // what GHDL says to a rejected design
	shows   string   // the assertions a counterexample breaks
	patched []string // equivDesign.patches: what was not compared
}

func (r equivResult) text(versions string) []byte {
	var b bytes.Buffer
	b.WriteString(equivHeader + versions)
	line := func(k, v string) {
		if v != "" {
			fmt.Fprintf(&b, "%s %s\n", k, v)
		}
	}
	line("verdict", r.verdict)
	line("shows", r.shows)
	line("fault", r.fault)
	line("gohard", r.gohard)
	line("ghdl", r.ghdl)
	for _, u := range r.uncut {
		line("uncut", u)
	}
	for _, u := range r.patched {
		line("patched", u)
	}
	line("harness", r.harness)
	return b.Bytes()
}

func parseEquiv(data []byte) equivResult {
	var r equivResult
	for _, l := range recordedLines(data) {
		k, v, _ := strings.Cut(l, " ")
		switch k {
		case "verdict":
			r.verdict = v
		case "shows":
			r.shows = v
		case "fault":
			r.fault = v
		case "harness":
			r.harness = v
		case "uncut":
			r.uncut = append(r.uncut, v)
		case "patched":
			r.patched = append(r.patched, v)
		case "gohard":
			r.gohard = v
		case "ghdl":
			r.ghdl = v
		}
	}
	return r
}

// check compares a recording with the design as it is now.
func (e *equivDesign) check(r equivResult, gap [2]string) []string {
	var probs []string
	bad := func(format string, a ...any) {
		probs = append(probs, fmt.Sprintf(format, a...))
	}
	h, err := e.harness(r.uncut)
	if err != nil {
		return []string{err.Error()}
	}
	if r.harness != h.hash() {
		bad("the recording is of another design: %s equiv", rerun)
	}
	verdict, _, _ := strings.Cut(r.verdict, " ")
	switch verdict {
	case "proven", "inductive", "bounded":
		if e.bad == nil || r.fault != "refuted: "+e.fault {
			bad("no fault is refuted, or another one: %q", r.fault)
		}
		if verdict == "inductive" != e.cuts && verdict != "bounded" {
			bad("%s is not what the proof can show", verdict)
		}
		if gap[0] != "" {
			bad("%s: remove it from %s", r.verdict, equivGaps)
		}
	case "differs", "undecided":
		if gap[0] != verdict {
			bad("%s without a reason in %s", verdict, equivGaps)
		}
	case "rejected":
		if gap[0] != "" {
			bad("%s: remove it from %s", r.verdict, equivGaps)
		}
	default:
		bad("no verdict: %q", r.verdict)
	}
	if verdict == "rejected" != (e.d == nil) {
		bad("%s, but now it is not so: %s equiv", verdict, rerun)
	}
	if verdict == "bounded" && r.verdict != e.bounded() {
		bad("%q, want %q", r.verdict, e.bounded())
	}
	if !slices.Equal(r.patched, e.patches()) {
		bad("patched %q, want %q", r.patched, e.patches())
	}
	if e.d == nil && (r.gohard != e.why || r.ghdl == "") {
		bad("rejected with %q, recorded %q", e.why, r.gohard)
	}
	return probs
}

func (e *equivDesign) bounded() string {
	return fmt.Sprintf("bounded to %d steps", e.depth)
}

// patches says what the text of both tools has in place of the design's:
// no verdict is about that.
func (e *equivDesign) patches() []string {
	var out []string
	one := func(s string) string {
		return strings.Join(strings.Fields(s), " ")
	}
	for i := 0; i < len(e.patch); i += 2 {
		out = append(out, one(e.patch[i])+" -> "+one(e.patch[i+1]))
	}
	return out
}

// equivHarness is what the tools read, but for GHDL's netlist.
type equivHarness struct {
	files   []namedFile
	uncut   []string
	cuts    []export.Cut
	ghdl    []string // the commands of Yosys that read GHDL's netlist
	prepare string   // one that writes it flat, for the names
}

func (h *equivHarness) hash() string {
	return equivRun{files: h.files}.hash()
}

// harness writes the files. uncut are the registers that GHDL's netlist
// does not name; those of a design with cuts are known only once that
// netlist is.
func (e *equivDesign) harness(uncut []string) (*equivHarness, error) {
	h := &equivHarness{files: slices.Clone(e.files), uncut: uncut}
	add := func(name string, data []byte) {
		h.files = append(h.files, namedFile{name, data})
	}
	add("options", []byte(strings.Join([]string{e.ghdl, e.generics, e.top,
		e.lib}, "\n")))
	if e.d == nil {
		return h, nil
	}
	good, err := export.RTLIL(e.d, export.Options{})
	if err != nil {
		return nil, err
	}
	bad, err := export.RTLIL(e.bad, export.Options{})
	if err != nil {
		return nil, err
	}
	add("adapter.il", adapter(e.d, e.top, e.verilog))
	add("gohard.il", good)
	add("fault.il", bad)
	net := "ghdl.il"
	h.ghdl = []string{"read_rtlil ghdl.il"}
	if e.verilog {
		net = "ghdl.v"
		h.ghdl = []string{"read_verilog ghdl.v"}
	}
	if e.fix != "" {
		h.ghdl = append(h.ghdl, e.fix)
	}
	ports, err := adapterPorts(h.files)
	if err != nil {
		return nil, err
	}
	h.ghdl = append(h.ghdl, export.PortChecks(e.top, ports)...)
	h.ghdl = append(h.ghdl, "read_rtlil adapter.il")
	h.prepare = strings.Join(h.ghdl, "; ") + "; hierarchy -check -top " +
		refTop + "; proc; flatten; memory_map; write_rtlil flat.il"
	eq := export.Equiv{
		Gold: export.EquivSide{Read: h.ghdl, Top: refTop},
		Gate: export.EquivSide{Read: []string{"read_rtlil gate.il"}},
	}
	eq.MultiClock = e.instants
	if e.tristate {
		eq.Gold.Flat = []string{"tribuf -formal", "chformal -remove"}
		eq.Gate.Flat = eq.Gold.Flat
	}
	eq.Files = []string{net, "adapter.il", "gate.il"}
	bounded, err := export.SBY(e.d, eq)
	if err != nil {
		return nil, err
	}
	proof := bounded
	eq.Gate.Top = export.TopID(e.d)
	if e.cuts {
		var c []cut
		for _, x := range cutsOf(e.d) {
			if !slices.Contains(uncut, x.ghdl) {
				c = append(c, x)
			}
		}
		eq.Gold.Flat, eq.Gate.Flat, eq.Cuts = cutScripts(c)
		if proof, err = export.SBY(e.d, eq); err != nil {
			return nil, err
		}
		add("base.sby", equivBaseMode(proof, e.timeout))
		add("gold.ys", stepScript(eq.Gold, "gold"))
		add("gate.ys", stepScript(eq.Gate, "gate"))
		add("step.sby", sbyMode([]byte(stepHarness), "", 0, e.timeout))
		h.cuts = eq.Cuts
	} else {
		add("prove.sby", sbyMode(proof, "", 0, e.timeout))
	}
	add("bounded.sby", sbyMode(bounded, "bmc", e.depth, e.timeout))
	return h, nil
}

// adapterPorts are the ports that the adapter connects of GHDL's top.
// Yosys would fit another width or leave out a port without a word.
func adapterPorts(files []namedFile) ([]export.PortShape, error) {
	i := slices.IndexFunc(files, func(f namedFile) bool {
		return f.name == "adapter.il"
	})
	n, err := export.ReadRTLIL(files[i].data)
	if err != nil {
		return nil, err
	}
	m := n.Modules[0]
	var out []export.PortShape
	for _, p := range m.Cells[0].Ports {
		s := export.PortShape{Name: strings.TrimPrefix(p.ID, `\`),
			Width: p.Sig.Width()}
		if s.Width > 0 {
			s.Dir = m.Wires[p.Sig[0].Net].Dir
		}
		out = append(out, s)
	}
	return out, nil
}

// stepScript writes one side as export.Step wants it.
func stepScript(s export.EquivSide, name string) []byte {
	cmds := slices.Clone(s.Read)
	cmds = append(cmds, "hierarchy -check -top "+s.Top, "proc", "flatten",
		"chformal -remove", "memory_map", "cd "+s.Top)
	cmds = append(cmds, s.Flat...)
	// Without expose, Yosys drops a register that nothing reads.
	cmds = append(
		cmds,
		"expose w:cut*",
		"cd ..",
		"opt_clean",
		"dffunmap",
		"opt_clean",
		"write_rtlil "+name+"_flat.il",
		"",
	)
	return []byte(strings.Join(cmds, "\n"))
}

// stepHarness proves what export.Step writes. All that is unknown in
// GoHard's netlist may be anything.
// There is no state, so one step is all; Bitwuzla sees words, which it
// needs for products. The step is from any state: a wire that still had
// the init of its register would limit it to the first one.
const stepHarness = `[options]
mode bmc
depth 1

[engines]
smtbmc bitwuzla

[script]
read_rtlil step.il
select -assert-none */w:* a:init %i
setundef -undriven -undef gold
xprop -formal -split-outputs -assume-def-inputs gold
setundef -undriven -anyseq gate
hierarchy -check -top miter
flatten
maccmap -unmap
opt_clean

[files]
step.il
`

func equivBaseMode(sby []byte, timeout int) []byte {
	t := strings.Replace(string(sbyMode(sby, "bmc", equivBase, timeout)),
		"smtbmc yices", "abc bmc3", 1)
	return []byte(t)
}

// sbyMode changes the mode of a harness: "" keeps pdr, the others run
// Yices on depth steps.
func sbyMode(sby []byte, mode string, depth, timeout int) []byte {
	t := string(sby)
	if mode != "" {
		t = strings.Replace(t, "abc pdr", "smtbmc yices", 1)
		t = strings.Replace(t, "mode prove", fmt.Sprintf("mode %s\ndepth %d",
			mode, depth), 1)
		// smtbmc has no $macc_v2, which some netlists of GoHard hold.
		t = strings.Replace(t, "hierarchy -check -top miter\nflatten\n",
			"hierarchy -check -top miter\nflatten\nmaccmap -unmap\n", 1)
	}
	return []byte(strings.Replace(t, "[options]\n",
		fmt.Sprintf("[options]\ntimeout %d\n", timeout), 1))
}

func (e *equivDesign) record(_ *ctx, tl *toolset) ([]byte, error) {
	tools := map[string]*tool{}
	versions := "#"
	for _, n := range []string{"ghdl", "yosys", "sby", "yices", "bitwuzla"} {
		t, err := tl.get(n)
		if err != nil {
			return nil, err
		}
		tools[n] = t
		versions += " " + n + " " + t.version
	}
	versions += "\n"
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return nil, err
	}
	defer w.close()
	put := func(fs []namedFile) error {
		for _, f := range fs {
			name := filepath.Join(w.dir, filepath.FromSlash(f.name))
			if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
				return err
			}
			if err := os.WriteFile(name, f.data, 0o644); err != nil {
				return err
			}
		}
		return nil
	}
	if err := put(e.files); err != nil {
		return nil, err
	}
	said, ok, err := e.synthesize(w.dir, tools)
	if err != nil {
		return nil, err
	}
	var r equivResult
	if e.d == nil {
		h, err := e.harness(nil)
		if err != nil {
			return nil, err
		}
		r = equivResult{verdict: "rejected", gohard: e.why, ghdl: said,
			harness: h.hash()}
		return r.text(versions), nil
	}
	if !ok {
		return nil, fmt.Errorf("ghdl: %s", said)
	}
	h, err := e.harness(nil)
	if err != nil {
		return nil, err
	}
	if err := put(h.files); err != nil {
		return nil, err
	}
	if e.cuts {
		out, code, err := tools["yosys"].run(w.dir, "-q", "-p", h.prepare)
		if err != nil || code != 0 {
			return nil, fmt.Errorf("yosys: %s %w", tail(out), err)
		}
		flat, err := os.ReadFile(filepath.Join(w.dir, "flat.il"))
		if err != nil {
			return nil, err
		}
		if h, err = e.harness(uncutBy(cutsOf(e.d),
			publicWires(flat))); err != nil {
			return nil, err
		}
		if err := put(h.files); err != nil {
			return nil, err
		}
	}
	r.uncut, r.harness, r.patched = h.uncut, h.hash(), e.patches()
	run := func(sby, gate string) (string, string, error) {
		b, err := os.ReadFile(filepath.Join(w.dir, gate))
		if err != nil {
			return "", "", err
		}
		if err := put([]namedFile{{"gate.il", b}}); err != nil {
			return "", "", err
		}
		out, _, err := tools["sby"].run(w.dir, "-f", sby)
		if err != nil {
			return "", "", err
		}
		_, rest, _ := strings.Cut(out, "DONE (")
		verdict, _, _ := strings.Cut(rest, ",")
		switch verdict {
		case "PASS", "FAIL", "TIMEOUT", "UNKNOWN":
			return verdict, broken(out), nil
		}
		if strings.Contains(out, "Found combinational logic loop") {
			return "LOOP", "", nil // no prover takes one
		}
		return "", "", fmt.Errorf("%s: %s", sby, tail(out))
	}
	prove := func(gate string) (string, string, error) {
		if !e.cuts {
			return run("prove.sby", gate)
		}
		v, shows, err := run("base.sby", gate)
		if err != nil || v != "PASS" {
			return v, shows, err
		}
		if err := e.step(w.dir, tools["yosys"], h.cuts); err != nil {
			return "", "", err
		}
		return run("step.sby", gate)
	}
	verdict, shows, err := prove("gohard.il")
	if err != nil {
		return nil, err
	}
	proof := prove
	switch {
	case verdict == "LOOP":
		r.verdict = "undecided"
	case verdict == "PASS" && e.cuts:
		r.verdict = "inductive"
	case verdict == "PASS":
		r.verdict = "proven"
	case verdict == "FAIL" && !e.cuts:
		r.verdict, r.shows = "differs", shows
	default:
		// The proof has no answer, which only says something of the
		// steps that a bounded check can take.
		proof = func(gate string) (string, string, error) {
			return run("bounded.sby", gate)
		}
		verdict, shows, err = proof("gohard.il")
		if err != nil {
			return nil, err
		}
		switch verdict {
		case "PASS":
			r.verdict = e.bounded()
		case "FAIL":
			r.verdict, r.shows = "differs", shows
		default:
			r.verdict = "undecided"
		}
	}
	if verdict == "PASS" {
		got, _, err := proof("fault.il")
		if err != nil {
			return nil, err
		}
		r.fault = "NOT REFUTED (" + got + "): " + e.fault
		if got == "FAIL" {
			r.fault = "refuted: " + e.fault
		}
	}
	return r.text(versions), nil
}

// step writes step.il from both netlists.
func (e *equivDesign) step(dir string, yosys *tool,
	cuts []export.Cut,
) error {
	var m [2]*export.Module
	for i, name := range []string{"gold", "gate"} {
		out, code, err := yosys.run(dir, "-q", name+".ys")
		if err != nil {
			return err
		}
		if code != 0 {
			return fmt.Errorf("yosys %s.ys: %s", name, tail(out))
		}
		b, err := os.ReadFile(filepath.Join(dir, name+"_flat.il"))
		if err != nil {
			return err
		}
		n, err := export.ReadRTLIL(b)
		if err != nil {
			return err
		}
		if len(n.Modules) != 1 {
			return fmt.Errorf("%s has %d modules", name, len(n.Modules))
		}
		m[i] = n.Modules[0]
	}
	b, err := export.Step(e.d, m[0], m[1], cuts)
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, "step.il"), b, 0o644)
}

// synthesize runs GHDL: it writes ghdl.il or ghdl.v, or returns what
// GHDL says against the design.
func (e *equivDesign) synthesize(dir string, tools map[string]*tool) (
	string, bool, error,
) {
	args := append([]string{"--std=08"}, strings.Fields(e.ghdl)...)
	for g := range strings.FieldsSeq(e.generics) {
		args = append(args, "-g"+g)
	}
	for _, f := range e.files[:e.vhdl] {
		args = append(args, f.name)
	}
	args = append(args, "-e", e.top)
	if e.verilog {
		args = append([]string{"--synth", "--out=verilog",
			"--work=" + e.lib}, args...)
		out, code, err := tools["ghdl"].run(dir, args...)
		i := strings.Index(out, "module ")
		if err != nil || code != 0 || i < 0 {
			return equivMessage(out), false, err
		}
		return "accepts", true, os.WriteFile(
			filepath.Join(dir, "ghdl.v"), []byte(out[i:]), 0o644)
	}
	out, code, err := tools["yosys"].run(dir, "-m", "ghdl", "-q", "-p",
		"ghdl "+strings.Join(args, " ")+"; write_rtlil ghdl.il")
	if err != nil || code != 0 {
		return equivMessage(out), false, err
	}
	return "accepts", true, nil
}

var errorLine = regexp.MustCompile(`(?m)^.*(?:error|exception|ERROR).*$`)

// equivMessage is the first error a tool prints.
func equivMessage(out string) string {
	if s := errorLine.FindString(out); s != "" {
		return "rejects: " + strings.TrimSpace(s)
	}
	return "rejects: " + strings.Join(strings.Fields(tail(out)), " ")
}

var brokenLine = regexp.MustCompile(
	`failed assertion miter\.\\?(\S+) at`)

// broken lists the assertions sby names.
func broken(out string) string {
	var s []string
	for _, m := range brokenLine.FindAllStringSubmatch(out, -1) {
		if !slices.Contains(s, m[1]) {
			s = append(s, m[1])
		}
	}
	return strings.Join(s, " ")
}

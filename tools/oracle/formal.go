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
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/corpus"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	formalaig "github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/export"
	formalmodel "github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/rtltest"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

// The formal section (#93): other provers agree with check --formal.
//
//   - ABC decides each property of the exported AIGER file (pdr), and
//     says in which step it is reached first (bmc2).
//   - Bitwuzla does the same for the first formalSteps steps of the
//     exported BTOR2 file, which this tool unrolls (btor2.go), as
//     Bitwuzla reads no states.
//   - SymbiYosys decides the properties of the netlist that GHDL makes
//     of the VHDL source: nothing of GoHard is on that way. The GHDL
//     plugin of Yosys stops with an assertion on these designs, so Yosys
//     reads the Verilog that GHDL writes. Its steps are changes of any
//     input, so the number of steps is recorded and not compared.
//
// Registers start with their declared value, as in GHDL's netlist.
//
// A recording has the hash of the sources and the exports and a line per
// property. CI proves the properties again and compares, without a tool.

const (
	fieldFormal     = "formal_sha256"
	formalOracleDir = "testdata/formal/oracle"
	formalHeader    = "# Recorded by go run ./tools/oracle --update " +
		"formal\n"
	// formalSteps is how far Bitwuzla and the bounded runs look.
	formalSteps = 12
	// formalBudget is small, as CI proves everything again.
	formalBudget = 5_000_000
)

// formalDesigns are the corpus designs with properties outside their
// testbench. Their top has the name of the design.
var formalDesigns = []string{"psl_comments", "psl_halt", "psl_named",
	"psl_simple", "psl_vunit"}

// formalDiffer are the known disagreements with SymbiYosys, by design
// and property, with who is right.
var formalDiffer = map[string]string{
	"samples/fell_was_high": ghdlSamples,
	"samples/rose_was_low":  ghdlSamples,
}

// ghdlSamples: in the first cycle GHDL's fell(a) and prev(a) may say
// that a was 1 and 0. No signal has two pasts, so GoHard is right.
const ghdlSamples = "GHDL gives each call registers of its own, which " +
	"start with any value"

// formalUnknown are the properties of designs from VHDL that GoHard does
// not decide within formalBudget, with the reason.
var formalUnknown = map[string]string{
	"psl_named/ack_all": "strong: the proof that ack always comes " +
		"needs a bound on a counter of 31 bits",
	"psl_named/ack_some": "the same counter",
}

var formalSection = &section{
	name: "formal",
	targets: func(x *ctx) ([]target, error) {
		var ts []target
		for _, n := range formalDesigns {
			d, ok := x.design(n)
			if !ok {
				continue // a repository of the oracle's own tests
			}
			ts = append(ts, target{
				Ref: entryRef{List: "designs", Name: n,
					Field: fieldFormal, After: fieldCoverage},
				Dir:   path.Join(d.dir(), "golden"),
				Files: []string{"formal.txt"},
			})
		}
		if len(ts) == 0 {
			return nil, nil
		}
		for _, n := range []string{"directives", "samples",
			"random"} {
			ts = append(ts, target{
				Ref: entryRef{List: "formal", Name: n},
				Dir: formalOracleDir, Files: []string{n + ".txt"},
			})
		}
		return ts, nil
	},
	record: func(x *ctx, tl *toolset, t target) ([]goldenFile, error) {
		cs, err := formalCases(x, t.Ref.Name)
		if err != nil {
			return nil, err
		}
		b, err := recordFormal(tl, cs)
		return []goldenFile{{Name: t.Files[0], Data: b}}, err
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		cs, err := formalCases(x, t.Ref.Name)
		if err != nil {
			return []string{err.Error()}
		}
		return checkFormal(cs, golden[0].Data)
	},
}

// formalCase is one design with properties.
type formalCase struct {
	name  string
	d     *rtl.Design
	model formalmodel.Options
	// files are the VHDL sources, nil for a design without any.
	files []sema.Source
	args  []string // of GHDL
}

func formalCases(x *ctx, name string) ([]formalCase, error) {
	switch name {
	case "random":
		return randomFormal(), nil
	case "directives", "samples":
		file := "testdata/formal/" + name + ".vhd"
		text, err := readRepo(x.root, file)
		if err != nil {
			return nil, err
		}
		c := formalCase{name: name,
			files: []sema.Source{{Path: name + ".vhd", Text: text}}}
		cfg := config.Defaults()
		return c.lower(sema.Analyze(sema.Input{Config: cfg,
			Files: c.files, Jobs: env.Sequential{}}))
	}
	m, err := corpus.ParseManifest(x.src)
	if err != nil {
		return nil, err
	}
	d, _ := m.Design(name)
	r := d.Runs()[0]
	src, err := r.Sources(func(rel string) ([]byte, error) {
		return readRepo(x.root, rel)
	})
	if err != nil {
		return nil, err
	}
	res, cfg, err := r.Analyze(src)
	if err != nil {
		return nil, err
	}
	c := formalCase{name: name}
	if cfg.PSL.Comments {
		c.args = append(c.args, "-fpsl")
	}
	for _, p := range r.Paths {
		if !strings.HasSuffix(p, "_tb.vhd") {
			c.files = append(c.files, sema.Source{Path: p, Text: src[p]})
		}
	}
	return c.lower(res)
}

func (c formalCase) lower(res *sema.Result) ([]formalCase, error) {
	d, ds := synth.Elaborate(res, synth.Options{Top: c.name,
		Properties: true})
	for _, x := range ds {
		if x.Severity == diag.Error {
			return nil, fmt.Errorf("%s: %s", c.name, x.Message)
		}
	}
	if d == nil {
		return nil, fmt.Errorf("%s: no netlist", c.name)
	}
	c.d, c.model.KeepInit = d, true
	return []formalCase{c}, nil
}

// randomFormal are designs with one cover and one assertion for each of
// their registers.
func randomFormal() []formalCase {
	var out []formalCase
	for seed := range uint64(40) {
		d := rtltest.Random(seed, rtltest.Config{Cells: 12, MaxWidth: 4,
			Mems: seed%2 == 0, Clocks: seed%3 == 0,
			Defined: seed%4 != 0})
		m := d.Module(d.Top)
		b, r := rtl.NewBuilder(d, m), rtltest.NewRand(seed)
		n := 0
		for i := range 5 {
			q := m.FindNet(fmt.Sprintf("r%d", i))
			if q == 0 {
				continue
			}
			w := m.Net(q).Width
			hit := b.Eq(m.Sig(q), rtl.C(r.Const(w, "01")))
			b.Property(rtl.Cover, fmt.Sprintf("c%d", i), hit, rtl.C("1"))
			hit = b.Eq(m.Sig(q), rtl.C(r.Const(w, "01")))
			b.Property(rtl.Assert, fmt.Sprintf("a%d", i), b.Not(hit),
				rtl.C("1"))
			n++
		}
		if in := m.FindNet("in0"); in != 0 && seed%5 == 1 {
			not := b.Not(b.Eq(m.Sig(in),
				rtl.C(r.Const(m.Net(in).Width, "01"))))
			b.Property(rtl.Assume, "in0_is_not", not, rtl.C("1"))
		}
		o := formalmodel.Options{Limit: 1 << 17}
		if n > 0 {
			if _, err := formalmodel.Build(d, d.Top, o); err != nil {
				continue // a loop without a value, or too large
			}
			out = append(out, formalCase{
				name: fmt.Sprintf("random%d", seed), d: d, model: o})
		}
	}
	return out
}

// formalRun is a case with GoHard's answers.
type formalRun struct {
	c    formalCase
	res  *prove.Result
	aig  []byte
	btor []byte
}

func (c formalCase) run() (*formalRun, error) {
	o := prove.Options{Model: c.model, Jobs: env.Sequential{},
		Limit: 1, Budget: formalBudget}
	res, err := prove.Run(c.d, o)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	r := &formalRun{c: c, res: res}
	if r.aig, err = export.AIGER(res.Model, true,
		export.Options{}); err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	if r.btor, err = export.BTOR2(res.Model,
		export.Options{}); err != nil {
		return nil, fmt.Errorf("%s: %w", c.name, err)
	}
	return r, nil
}

func (r *formalRun) hash() string {
	h := sha256.New()
	put := func(b []byte) {
		fmt.Fprintf(h, "%d\n", len(b))
		h.Write(b)
	}
	put(r.aig)
	put(r.btor)
	for _, f := range r.c.files {
		put(f.Text)
	}
	return hex.EncodeToString(h.Sum(nil))
}

// formalVerdict is what a prover says of a property: "never", "at N", the
// first step that reaches it, "within N", never in the steps up to N, or
// "live": only a run without an end violates it.
func formalVerdict(p *prove.Property) string {
	switch {
	case p.Loop >= 0:
		return "live"
	case p.Trace != nil:
		return "at " + strconv.Itoa(p.Trace.Steps()-1)
	case p.Status == prove.Proved || p.Status == prove.Unreachable:
		return "never"
	}
	return "unknown"
}

// agree reports whether what another prover says fits. steps: the
// lengths must be the same.
func agree(ours, theirs string, steps bool) bool {
	if ours == "live" {
		// The files have only what a run with an end shows.
		return !strings.HasPrefix(theirs, "at ")
	}
	at, reached := strings.CutPrefix(ours, "at ")
	if n, ok := strings.CutPrefix(theirs, "within "); ok {
		a, _ := strconv.Atoi(at)
		b, err := strconv.Atoi(n)
		return err == nil && (ours == "never" || reached && a > b)
	}
	if !steps {
		return reached == strings.HasPrefix(theirs, "at ") &&
			(reached || theirs == ours)
	}
	return ours == theirs && ours != "unknown"
}

var formalTools = []string{"abc", "bitwuzla", "sby"}

func recordFormal(tl *toolset, cs []formalCase) ([]byte, error) {
	names := []string{"yosys", "yosys-abc", "bitwuzla"}
	if cs[0].files != nil {
		names = append(names, "ghdl", "sby")
	}
	tools := map[string]*tool{}
	var versions []string
	for _, n := range names {
		t, err := tl.get(n)
		if err != nil {
			return nil, err
		}
		tools[n] = t
		versions = append(versions, n+" "+t.version)
	}
	var b bytes.Buffer
	b.WriteString(formalHeader)
	fmt.Fprintf(&b, "# %s\n# property | gohard | %s\n",
		strings.Join(versions, ", "), strings.Join(formalTools, " | "))
	for _, c := range cs {
		r, err := c.run()
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "design %s %s\n", c.name, r.hash())
		if err := r.ask(tools, &b); err != nil {
			return nil, fmt.Errorf("%s: %w", c.name, err)
		}
	}
	return b.Bytes(), nil
}

func (r *formalRun) ask(tools map[string]*tool, b *bytes.Buffer) error {
	w, err := newWorkDir(nil, nil)
	if err != nil {
		return err
	}
	defer w.close()
	// ABC reads no file with liveness properties.
	g, err := formalaig.Read(r.aig)
	if err != nil {
		return err
	}
	g.Justice, g.Fairness = nil, nil
	if err := w.put("m.aig", g.Binary()); err != nil {
		return err
	}
	u, err := parseBTOR2(r.btor)
	if err != nil {
		return err
	}
	var net *ghdlNet
	if r.c.files != nil {
		if net, err = r.c.ghdl(tools["ghdl"], w); err != nil {
			return err
		}
	}
	for i := range r.res.Props {
		p := &r.res.Props[i]
		says := []string{"", "", "-"}
		if says[0], err = askABC(tools["yosys-abc"], w, i); err != nil {
			return err
		}
		if says[1], err = askBitwuzla(tools["bitwuzla"], w, u,
			i); err != nil {
			return err
		}
		if net != nil {
			if says[2], err = net.ask(tools["sby"], w, p); err != nil {
				return err
			}
		}
		line := strings.Join(append([]string{p.Name, formalVerdict(p)},
			says...), " | ")
		if s := formalProblem(
			r.c.name,
			p.Name,
			formalVerdict(p),
			says,
		); s != "" {
			return fmt.Errorf("%s: %s", line, s)
		}
		fmt.Fprintln(b, line)
	}
	return nil
}

// formalProblem says what is wrong with the answers of the provers.
func formalProblem(design, prop, ours string, says []string) string {
	key := design + "/" + prop
	if _, known := formalUnknown[key]; ours == "unknown" &&
		!strings.HasPrefix(design, "random") {
		if !known {
			return "GoHard does not decide it"
		}
		return ""
	} else if ours == "unknown" {
		// A random design may contradict itself or never come to rest.
		return ""
	} else if known {
		return "formalUnknown lists it but GoHard decides it"
	}
	for i, s := range says {
		sby := i == 2
		if sby && s == "-" {
			continue
		}
		_, known := formalDiffer[key]
		if ok := agree(ours, s, !sby); ok == (sby && known) {
			if ok {
				return "formalDiffer lists it but SymbiYosys agrees"
			}
			return formalTools[i] + " disagrees"
		}
	}
	return ""
}

func (w *workDir) put(name string, data []byte) error {
	return os.WriteFile(filepath.Join(w.dir, name), data, 0o644)
}

var (
	abcFrame = regexp.MustCompile(`asserted in frame (\d+)`)
	// abcConst is a property that became a constant when ABC read it.
	// bmc2 has to find that it is not the constant 1.
	abcConst = regexp.MustCompile(`lat = +0  and = +0 `)
)

func askABC(t *tool, w *workDir, prop int) (string, error) {
	read := fmt.Sprintf("read_aiger m.aig; fold; cone -O %d; ", prop)
	out, _, err := t.run(
		w.dir,
		"-c",
		read+"strash; scleanup; print_stats; pdr -T 20",
	)
	if err != nil {
		return "", err
	}
	if strings.Contains(out, "Property proved") {
		return "never", nil
	}
	// The run that pdr finds need not be the shortest, and it does not
	// say so if the first step is one.
	constant := abcConst.MatchString(out)
	out, _, err = t.run(w.dir, "-c", read+"bmc2 -F 200")
	if err != nil {
		return "", err
	}
	if strings.Contains(out, "No output failed in 199 frames") {
		if constant {
			return "never", nil
		}
		return "within 198", nil
	}
	m := abcFrame.FindStringSubmatch(out)
	if m == nil {
		return "", fmt.Errorf("abc: %s", tail(out))
	}
	return "at " + m[1], nil
}

func askBitwuzla(t *tool, w *workDir, u *btor2, prop int) (string, error) {
	for k := range formalSteps + 1 {
		text, err := u.unroll(prop, k)
		if err != nil {
			return "", err
		}
		if err := w.put("m.btor2", text); err != nil {
			return "", err
		}
		out, _, err := t.run(w.dir, "--lang", "btor2", "m.btor2")
		if err != nil {
			return "", err
		}
		switch strings.TrimSpace(out) {
		case "sat":
			return "at " + strconv.Itoa(k), nil
		case "unsat":
		default:
			return "", fmt.Errorf("bitwuzla: %s", tail(out))
		}
	}
	return "within " + strconv.Itoa(formalSteps), nil
}

// ghdlNet is the Verilog that GHDL writes for a design, without its
// checks, and the net of each of them.
type ghdlNet struct {
	text  string
	clock string
	nets  map[string]string // by the label that GHDL gives
	top   string
}

var (
	ghdlAssert = regexp.MustCompile(`(?s)  (?:\(\*[^\n]*?\*\) )?` +
		`always @\*\n    if \(!(\w+)\)\n      \$fatal\(1, ` +
		`"assertion(\(cover\))? failure (\w+)"\);\n`)
	// The state of a directive with an abort has no first value: it is
	// given the one of the abort.
	ghdlAbort = regexp.MustCompile(`always @\(posedge \w+ or ` +
		`posedge (\w+)\)\n    if \(\w+\)\n      (\w+ <= [^\n]*;)\n` +
		`    else\n[^\n]*\n`)
	ghdlCover = regexp.MustCompile(
		`  (\w+): assert (\w+) = '1' severity note; --  cover\n`)
)

func (c formalCase) ghdl(t *tool, w *workDir) (*ghdlNet, error) {
	args := append([]string{"--synth", "--std=08", "-fpsl",
		"--out=verilog"}, c.args...)
	for _, f := range c.files {
		name := path.Base(f.Path)
		if err := w.put(name, f.Text); err != nil {
			return nil, err
		}
		args = append(args, name)
	}
	out, code, err := t.run(w.dir, append(args, "-e", c.name)...)
	if err != nil {
		return nil, err
	}
	i := strings.Index(out, "module ")
	if code != 0 || i < 0 {
		return nil, fmt.Errorf("ghdl: %s", tail(out))
	}
	n := &ghdlNet{text: out[i:], clock: "clk", nets: map[string]string{},
		top: c.name}
	for _, m := range ghdlAssert.FindAllStringSubmatch(n.text, -1) {
		if m[2] == "" { // else it is the cover of an assertion's start
			n.nets[m[3]] = m[1]
		}
	}
	for _, m := range ghdlCover.FindAllStringSubmatch(n.text, -1) {
		n.nets[m[1]] = m[2]
	}
	n.text = ghdlAbort.ReplaceAllString(n.text, "$0  initial\n    $2\n")
	n.text = ghdlAssert.ReplaceAllString(n.text, "")
	n.text = ghdlCover.ReplaceAllString(n.text, "")
	if strings.Contains(n.text, "$fatal") ||
		strings.Contains(n.text, "severity") {
		return nil, errors.New("ghdl: a check in an unknown form")
	}
	return n, nil
}

var sbyFrame = regexp.MustCompile(`counterexample trace|` +
	`Checking assertions in step (\d+)`)

func (n *ghdlNet) ask(sby *tool, w *workDir, p *prove.Property) (string,
	error,
) {
	label := strings.NewReplacer("@work", "", ".", "_").Replace(p.Name)
	net, ok := n.nets[label]
	if !ok {
		return "", fmt.Errorf("ghdl: no check %s", label)
	}
	if p.Cover {
		net = "!" + net
	}
	// GHDL drops the clock of a PSL directive.
	i := strings.LastIndex(n.text, "endmodule")
	text := n.text[:i] + "  always @(posedge " + n.clock + ") check: " +
		"assert (" + net + ");\nendmodule\n"
	if err := w.put("m.v", []byte(text)); err != nil {
		return "", err
	}
	run := func(mode, engine string) (string, string, error) {
		f := "[options]\nmode " + mode + "\nmulticlock on\ndepth 24\n" +
			"timeout 60\n[engines]\n" + engine + "\n[script]\n" +
			"read_verilog -formal -sv m.v\nprep -top " + n.top +
			"\n[files]\nm.v\n"
		if err := w.put("m.sby", []byte(f)); err != nil {
			return "", "", err
		}
		out, _, err := sby.run(w.dir, "-f", "m.sby")
		if err != nil {
			return "", "", err
		}
		_, rest, _ := strings.Cut(out, "DONE (")
		v, _, _ := strings.Cut(rest, ",")
		return v, out, nil
	}
	v, out, err := run("prove", "abc pdr")
	switch {
	case err != nil:
		return "", err
	case v == "PASS":
		return "never", nil
	case v != "FAIL" && v != "TIMEOUT":
		return "", fmt.Errorf("sby: %s", tail(out))
	}
	if v, out, err = run("bmc", "smtbmc bitwuzla"); err != nil {
		return "", err
	}
	if v == "PASS" {
		return "within 23", nil
	}
	step := ""
	for _, m := range sbyFrame.FindAllStringSubmatch(out, -1) {
		if m[1] != "" {
			step = m[1]
		}
	}
	if v != "FAIL" || step == "" {
		return "", fmt.Errorf("sby: %s", tail(out))
	}
	return "at " + step, nil
}

// checkFormal checks a recording without any tool.
func checkFormal(cs []formalCase, data []byte) []string {
	var probs []string
	bad := func(format string, a ...any) {
		probs = append(probs, fmt.Sprintf(format, a...)+": "+rerun+
			" formal")
	}
	lines := recordedLines(data)
	next := func() string {
		if len(lines) == 0 {
			return ""
		}
		l := lines[0]
		lines = lines[1:]
		return l
	}
	for _, c := range cs {
		r, err := c.run()
		if err != nil {
			bad("%v", err)
			return probs
		}
		if next() != "design "+c.name+" "+r.hash() {
			bad("%s: the source, the model or the export changed", c.name)
		}
		for i := range r.res.Props {
			p := &r.res.Props[i]
			f := strings.Split(next(), " | ")
			if len(f) != 2+len(formalTools) || f[0] != p.Name {
				bad("%s: no line for %s", c.name, p.Name)
				return probs
			}
			if f[1] != formalVerdict(p) {
				bad("%s: %s is %q, recorded %q", c.name, p.Name,
					formalVerdict(p), f[1])
			}
			if c.files != nil && f[4] == "-" {
				bad("%s: %s: no answer of sby", c.name, p.Name)
			}
			if s := formalProblem(c.name, p.Name, f[1],
				slices.Clone(f[2:])); s != "" {
				bad("%s: %s: %s", c.name, p.Name, s)
			}
		}
	}
	if len(lines) > 0 {
		bad("%d lines too many", len(lines))
	}
	return probs
}

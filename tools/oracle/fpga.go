package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/impl/replay"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/export"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/span"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
	"github.com/connerohnesorge/gohard/v2/internal/techmap"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// The FPGA sections (#88): what Yosys, nextpnr and the bitstream
// packers make of the designs of the `fpga` list of corpus.yaml. The
// tools come from the .#fpga shell and only --update runs them; other
// versions than impl.Pinned are refused.

// fpgaDesign is one entry of the fpga list.
type fpgaDesign struct {
	Name    string              `yaml:"name"`
	Path    string              `yaml:"path"`
	Top     string              `yaml:"top"`
	Files   []string            `yaml:"files"`
	Vectors string              `yaml:"vectors"`
	Builds  []fpgaBuild         `yaml:"builds"`
	Cases   map[string][]string `yaml:"cases"`

	// Frontend is "gohard" for the designs of #107 (fpga_slice.go), and
	// Trees are folders of other places that they need.
	Frontend string     `yaml:"frontend"`
	Trees    []fpgaTree `yaml:"trees"`
	// Seeds is how many placements the fmax section compares.
	Seeds int `yaml:"seeds"`
	// Slow designs keep no replay, and the check does not simulate them:
	// it compares the hashes of what goes into the tools.
	Slow bool `yaml:"slow"`
	// Placements and Faults are how many seeds and faults of the
	// bitstream icesim tries.
	Placements int      `yaml:"placements"`
	Faults     int      `yaml:"faults"`
	UART       fpgaUART `yaml:"uart"`
}

type fpgaBuild struct {
	Name        string `yaml:"name"`
	Part        string `yaml:"part"`
	Chip        string `yaml:"chip"`
	Constraints string `yaml:"constraints"`
	// Frontend is "" or "ghdl" for GHDL, "ghdl-plugin", or "gohard" for
	// GoHard's own netlist: mapped by GoHard on iCE40, by Yosys on the
	// other families.
	Frontend string `yaml:"frontend"`
}

// fpgaRoot is the project folder in the simulated environment.
const fpgaRoot = "/fpga"

func (x *ctx) fpga(name string) fpgaDesign {
	for _, d := range x.man.FPGA {
		if d.Name == name {
			return d
		}
	}
	return fpgaDesign{}
}

// fpgaTargets lists one target per design that has files to record.
func fpgaTargets(field string, files func(d fpgaDesign) []string) func(
	*ctx) ([]target, error) {
	return func(x *ctx) ([]target, error) {
		var ts []target
		for _, d := range x.man.FPGA {
			if fs := files(d); len(fs) > 0 {
				ts = append(ts, target{Ref: entryRef{List: "fpga",
					Name: d.Name, Field: field, After: "top"},
					Dir: path.Join(d.Path, "golden"), Files: fs})
			}
		}
		return ts, nil
	}
}

func recordingName(b fpgaBuild) string { return b.Name + ".replay.gz" }
func recordName(b fpgaBuild) string    { return b.Name + ".record.json" }

// implSection records whole builds: every program run with its output
// files (the CI tests of internal/impl and internal/cli replay them),
// and the implementation record made from them, which has the cell
// counts, the utilization, the clocks and the critical paths.
var implSection = &section{
	name: "impl",
	targets: fpgaTargets("impl_sha256", func(d fpgaDesign) []string {
		var out []string
		for _, b := range d.Builds {
			if !d.Slow {
				out = append(out, recordingName(b))
			}
			out = append(out, recordName(b))
		}
		return out
	}),
	record: func(x *ctx, _ *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		var out []goldenFile
		for _, b := range d.Builds {
			rec, data, _, err := recordBuild(x, d, b, nil)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", b.Name, err)
			}
			if !d.Slow {
				enc, err := rec.Encode()
				if err != nil {
					return nil, err
				}
				out = append(out, goldenFile{recordingName(b), enc})
			}
			out = append(out, goldenFile{recordName(b), data})
		}
		return out, nil
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		d := x.fpga(t.Ref.Name)
		var probs []string
		for i, b := range d.Builds {
			if d.Slow {
				if err := checkSlow(x, d, b, golden[i].Data); err != nil {
					probs = append(probs, b.Name+": "+err.Error()+": "+
						rerun)
				}
				continue
			}
			got, err := replayBuild(x, d, b, golden[2*i].Data)
			if err != nil {
				probs = append(probs, b.Name+": "+err.Error()+": "+rerun)
				continue
			}
			want := golden[2*i+1]
			if n, a, g, ok := trace.FirstDiff(want.Data, got); ok {
				probs = append(probs, fmt.Sprintf("%s line %d: golden "+
					"%q, GoHard %q: %s", want.Name, n, a, g, rerun))
			}
		}
		return probs
	},
}

// bitstreamSection records the bitstream hashes. Recording builds each
// design a second time from nothing and fails when a byte differs.
var bitstreamSection = &section{
	name: "bitstream",
	targets: fpgaTargets("bitstream_sha256",
		func(d fpgaDesign) []string {
			if len(d.Builds) == 0 {
				return nil
			}
			return []string{"bitstream.txt"}
		}),
	record: func(x *ctx, _ *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		var out strings.Builder
		for _, b := range d.Builds {
			var first []byte
			for i := range 2 {
				_, data, bits, err := recordBuild(x, d, b, nil)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", b.Name, err)
				}
				both := append(data, bits...)
				if i > 0 && !bytes.Equal(first, both) {
					return nil, fmt.Errorf("%s: two builds differ",
						b.Name)
				}
				first = both
				if i > 0 {
					line, err := bitstreamLine(b, data)
					if err != nil {
						return nil, err
					}
					out.WriteString(line)
				}
			}
		}
		return []goldenFile{{"bitstream.txt", []byte(out.String())}}, nil
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		d := x.fpga(t.Ref.Name)
		var out strings.Builder
		for _, b := range d.Builds {
			data, err := readRepo(x.root, path.Join(t.Dir,
				recordName(b)))
			if err != nil {
				return []string{err.Error()}
			}
			line, err := bitstreamLine(b, data)
			if err != nil {
				return []string{err.Error()}
			}
			out.WriteString(line)
		}
		if n, a, g, ok := trace.FirstDiff(golden[0].Data,
			[]byte(out.String())); ok {
			return []string{fmt.Sprintf("bitstream.txt line %d: %q, "+
				"the impl section has %q: %s", n, a, g, rerun)}
		}
		return nil
	},
}

func bitstreamLine(b fpgaBuild, record []byte) (string, error) {
	r, err := impl.Unmarshal(record)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s %s %d %s\n", b.Name, r.Bitstream.Path,
		r.Bitstream.Size, r.Bitstream.SHA256), nil
}

// constraintsSection records what nextpnr says about each constraint
// file of `cases`, valid and broken ones.
var constraintsSection = &section{
	name: "constraints",
	targets: fpgaTargets("constraints_sha256",
		func(d fpgaDesign) []string {
			if len(d.Cases) == 0 {
				return nil
			}
			return []string{"constraints.txt"}
		}),
	record: func(x *ctx, _ *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		var out strings.Builder
		for _, c := range d.constraintCases() {
			rec, _, _, err := recordBuild(x, d, c.build, &c)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.file, err)
			}
			text, err := verdict(x, d, c, rec)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", c.file, err)
			}
			out.WriteString(text)
		}
		return []goldenFile{{"constraints.txt",
			[]byte(out.String())}}, nil
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		d := x.fpga(t.Ref.Name)
		got := map[string]string{}
		for _, m := range caseHeader.FindAllStringSubmatch(
			string(golden[0].Data), -1) {
			got[m[1]] = m[2]
		}
		var probs []string
		for _, c := range d.constraintCases() {
			h, err := caseHash(x, d, c)
			switch {
			case err != nil:
				probs = append(probs, err.Error())
			case got[c.file] == "":
				probs = append(probs, c.file+" is not recorded: "+rerun)
			case got[c.file] != h:
				probs = append(probs, c.file+" changed since it was "+
					"recorded: "+rerun)
			}
			delete(got, c.file)
		}
		for _, f := range sortedKeys(got) {
			probs = append(probs, f+" is recorded but not listed: "+
				rerun)
		}
		return probs
	},
}

// constraintCase is one constraint file and the build it is judged in.
type constraintCase struct {
	file  string // below the design folder
	build fpgaBuild
}

func (d fpgaDesign) constraintCases() []constraintCase {
	var out []constraintCase
	for _, b := range d.Builds {
		ext := path.Ext(b.Constraints)
		if slices.ContainsFunc(out, func(c constraintCase) bool {
			return path.Ext(c.file) == ext
		}) {
			continue // another part of the same family
		}
		for _, n := range d.Cases[ext[1:]] {
			out = append(out, constraintCase{"cases/" + n + ext, b})
		}
	}
	return out
}

// caseHeader is the first line of a case in constraints.txt.
var caseHeader = regexp.MustCompile(`(?m)^file (\S+) (\S+)$`)

// caseHash hashes what a verdict depends on: the constraint file and
// the design's sources.
func caseHash(x *ctx, d fpgaDesign, c constraintCase) (string, error) {
	h := sha256.New()
	for _, f := range append([]string{c.file}, d.Files...) {
		data, err := readRepo(x.root, path.Join(d.Path, f))
		if err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\n%d\n", f, len(data))
		h.Write(data)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

var nextpnrLine = regexp.MustCompile(`(?m)^(?:ERROR|Warning): .*$`)

var nextpnrCrash = regexp.MustCompile(`(?m)^terminate called .*$`)

// verdict is the text recorded for one case: accept, reject or crash, and the
// error and warning lines, those about timing left out.
func verdict(x *ctx, d fpgaDesign, c constraintCase,
	rec replay.Recording,
) (string, error) {
	h, err := caseHash(x, d, c)
	if err != nil {
		return "", err
	}
	i := slices.IndexFunc(rec.Runs, func(r replay.Run) bool {
		return slices.Contains(r.Args, "--write")
	})
	if i < 0 {
		return "", errors.New("nextpnr did not run")
	}
	run := rec.Runs[i]
	var b strings.Builder
	name := path.Base(run.Path)
	fmt.Fprintf(&b, "file %s %s\ntool %s %s\npart %s\n", c.file, h,
		name, impl.Pinned[name], c.build.Part)
	lines := nextpnrLine.FindAllString(string(run.Stderr)+
		string(run.Stdout), -1)
	switch {
	case run.Exit == 0:
		b.WriteString("accept\n")
	case nextpnrCrash.Match(run.Stderr):
		fmt.Fprintf(&b, "crash %s\n", nextpnrCrash.Find(run.Stderr))
	default:
		fmt.Fprintf(&b, "reject exit %d\n", run.Exit)
	}
	for _, l := range lines {
		if !strings.Contains(l, "Max frequency for clock") {
			b.WriteString(l + "\n")
		}
	}
	b.WriteString("\n")
	return b.String(), nil
}

// fpgaOptions is the build of d for b in e, whose root holds the
// project files. constraints replaces the build's constraint file.
func fpgaOptions(x *ctx, d fpgaDesign, b fpgaBuild, e env.Env,
	root, constraints string,
) (impl.Options, error) {
	part, err := impl.ParsePart(b.Part, b.Chip)
	if err != nil {
		return impl.Options{}, err
	}
	res, err := analyzeFPGA(x, d)
	if err != nil {
		return impl.Options{}, err
	}
	des, err := impl.Select(res, d.Top)
	if err != nil {
		return impl.Options{}, err
	}
	pins, err := readRepo(x.root, path.Join(d.Path, constraints))
	if err != nil {
		return impl.Options{}, err
	}
	front, err := fpgaFrontend(b, part, res, des)
	if err != nil {
		return impl.Options{}, err
	}
	return impl.Options{Env: e, Root: root, Target: b.Name,
		Gohard: "oracle", Part: part, Seed: 1, Top: des.Top,
		Signals: des.Signals, Instances: des.Instances,
		Timeout:  10 * time.Minute,
		Frontend: front,
		Constraints: []impl.File{{Path: constraints, Data: pins,
			Role: "constraints"}}}, nil
}

// fpgaFrontend makes the front end of the build b.
func fpgaFrontend(b fpgaBuild, part parts.Part, res *sema.Result,
	des impl.Design,
) (impl.Frontend, error) {
	if b.Frontend != "gohard" {
		return impl.VHDL{Files: des.Files, Standard: "2008",
			Top: des.Top, Plugin: b.Frontend == "ghdl-plugin"}, nil
	}
	d, ds := synth.Elaborate(res, synth.Options{
		Top: "work." + strings.ToLower(des.Top)})
	if d == nil {
		return nil, fmt.Errorf("synthesis: %v", ds)
	}
	lines := map[string]*span.Index{}
	for _, f := range des.Files {
		lines[f.Path] = span.NewIndex(f.Data)
	}
	o := export.Options{Texts: func(f span.FileID) *span.Index {
		return lines[d.FilePath(f)]
	}}
	if part.Family != parts.ICE40 {
		text, err := export.RTLIL(d, o)
		return impl.RTLIL{Text: text, Inputs: des.Files}, err
	}
	dev := techmap.UP5K
	if part.Device == "hx1k" {
		dev = techmap.HX1K
	}
	d, _, err := techmap.Map(d, techmap.Options{Device: dev})
	if err != nil {
		return nil, err
	}
	o.Mapped = true
	text, err := export.JSON(d, o)
	return impl.Mapped{JSON: text, Inputs: des.Files}, err
}

// analyzeFPGA is GoHard's analysis of the design, which must be clean.
func analyzeFPGA(x *ctx, d fpgaDesign) (*sema.Result, error) {
	in := sema.Input{Config: config.Defaults()}
	for _, f := range d.Files {
		text, err := readRepo(x.root, path.Join(d.Path, f))
		if err != nil {
			return nil, err
		}
		in.Files = append(in.Files, sema.Source{Path: f, Text: text})
	}
	res := sema.Analyze(in)
	for _, dd := range res.Diagnostics {
		if dd.Severity == diag.Error {
			return nil, fmt.Errorf("%s:%d: %s", dd.Path, dd.Line,
				dd.Message)
		}
	}
	return res, nil
}

// recordBuild runs the tools in a fresh folder and returns what they
// did, the record and the bitstream. For a constraint case the build
// may fail, and only the recording is returned.
func recordBuild(x *ctx, d fpgaDesign, b fpgaBuild, c *constraintCase) (
	replay.Recording, []byte, []byte, error,
) {
	none := replay.Recording{}
	if d.native() {
		rec, r, bits, err := commandBuild(x, d, b, d.Frontend, 1)
		if err != nil {
			return none, nil, nil, err
		}
		data, err := impl.Marshal(r)
		return rec, data, bits, err
	}
	files := map[string][]byte{}
	order := append(slices.Clone(d.Files), b.Constraints)
	pins := b.Constraints
	if c != nil {
		pins = c.file
		order = append(order, pins)
	}
	for _, f := range order {
		data, err := readRepo(x.root, path.Join(d.Path, f))
		if err != nil {
			return none, nil, nil, err
		}
		files[f] = data
	}
	w, err := newWorkDir(files, order)
	if err != nil {
		return none, nil, nil, err
	}
	defer w.close()
	e := realenv.New(realenv.Options{Dir: w.dir})
	out := impl.Dir + "/" + b.Name
	r := &replay.Recorder{Executor: e.Executor, FS: e.FS, Out: out,
		CleanFile: impl.Normalize, CleanOutput: impl.NormalizeLog}
	e.Executor = r
	o, err := fpgaOptions(x, d, b, e, w.dir, pins)
	if err != nil {
		return none, nil, nil, err
	}
	rec, ds := impl.Run(context.Background(), o)
	for _, dd := range ds {
		// nextpnr crashes on some broken files; that is a verdict too.
		crashed := c != nil && dd.Code == diag.ImplToolFailed
		if dd.Code == diag.ImplToolVersion ||
			dd.Class() == diag.Tool && !crashed || rec == nil && c == nil {
			return none, nil, nil, fmt.Errorf("%s (the recordings "+
				"are made in nix develop .#fpga)", dd.Message)
		}
	}
	if rec == nil {
		return r.Recording(), nil, nil, nil
	}
	data, err := os.ReadFile(filepath.Join(w.dir, filepath.FromSlash(
		out+"/"+impl.RecordFile)))
	if err != nil {
		return none, nil, nil, err
	}
	bits, err := os.ReadFile(filepath.Join(w.dir, filepath.FromSlash(
		out+"/"+rec.Bitstream.Path)))
	return r.Recording(), data, bits, err
}

// replayBuild runs the flow over a recording in a simulated
// environment and returns the record it writes.
func replayBuild(x *ctx, d fpgaDesign, b fpgaBuild, recording []byte) (
	[]byte, error,
) {
	if d.native() {
		return commandReplay(x, d, b, recording)
	}
	rec, err := replay.Decode(recording)
	if err != nil {
		return nil, err
	}
	sim := simenv.New(simenv.Options{Dir: fpgaRoot})
	if b.Frontend == "ghdl-plugin" {
		if err := placePlugin(sim.FS, rec); err != nil {
			return nil, err
		}
	}
	e := sim.Env()
	e.Executor = rec.Executor(e.FS)
	o, err := fpgaOptions(x, d, b, e, fpgaRoot, b.Constraints)
	if err != nil {
		return nil, err
	}
	r, ds := impl.Run(context.Background(), o)
	for _, dd := range ds {
		if dd.Code != diag.ImplTiming { // slow misses it on purpose
			return nil, errors.New(dd.Message)
		}
	}
	if r == nil {
		return nil, errors.New("no record")
	}
	return e.FS.ReadFile(fpgaRoot + "/" + impl.Dir + "/" + b.Name + "/" +
		impl.RecordFile)
}

// placePlugin puts the pinned GHDL plugin next to the recorded Yosys:
// the flow takes its version from the link.
func placePlugin(fsys *simenv.FS, rec replay.Recording) error {
	for _, r := range rec.Runs {
		if path.Base(r.Path) != "yosys" {
			continue
		}
		dir := path.Join(path.Dir(path.Dir(r.Path)), "share", "yosys",
			"plugins")
		if err := fsys.MkdirAll(dir, 0o755); err != nil {
			return err
		}
		return fsys.Symlink("/nix/store/"+strings.Repeat("0", 32)+"-"+
			impl.Pinned["ghdl-plugin"]+"/ghdl.so",
			path.Join(dir, "ghdl.so"))
	}
	return errors.New("yosys did not run")
}

// yosysPorts reads the ports of the only module of a write_json file.
func yosysPorts(data []byte, top string) (string, error) {
	var j struct {
		Modules map[string]struct {
			Ports map[string]struct {
				Direction string `json:"direction"`
				Bits      []any  `json:"bits"`
			} `json:"ports"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(data, &j); err != nil {
		return "", err
	}
	m, ok := j.Modules[top]
	if !ok {
		return "", fmt.Errorf("no module %s", top)
	}
	var b strings.Builder
	for _, n := range sortedKeys(m.Ports) {
		p := m.Ports[n]
		fmt.Fprintf(&b, "%s %s %d\n", n, p.Direction, len(p.Bits))
	}
	return b.String(), nil
}

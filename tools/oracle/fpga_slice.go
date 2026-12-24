package main

import (
	"bytes"
	"context"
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

	"github.com/connerohnesorge/gohard/v3/internal/cli"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v3/internal/impl"
	"github.com/connerohnesorge/gohard/v3/internal/impl/replay"
	"github.com/connerohnesorge/gohard/v3/tools/icesim/icebox"
)

// The designs with `frontend: gohard` are those of #107: GoHard's own
// synthesis and mapping, then nextpnr and icepack. They are built with
// the command itself, `gohard impl --target <build>`, so that their
// gohard.yaml and all it does before nextpnr are part of the check.

// fpgaTree is a folder of the repository that a design needs at another
// place, without the files of Omit.
type fpgaTree struct {
	From string   `yaml:"from"`
	To   string   `yaml:"to"`
	Omit []string `yaml:"omit"`
}

// fpgaUART is a serial output, a bit of it taking Clocks.
type fpgaUART struct {
	Port   string `yaml:"port"`
	Clocks int    `yaml:"clocks"`
}

func (d fpgaDesign) native() bool { return d.Frontend == "gohard" }

// projectFiles are the files `gohard impl` and `gohard check --sim`
// read, by path below the design folder, and their paths in order.
func (d fpgaDesign) projectFiles(x *ctx) (map[string][]byte, []string,
	error,
) {
	files := map[string][]byte{}
	add := func(name, from string) error {
		data, err := readRepo(x.root, from)
		files[name] = data
		return err
	}
	names := append([]string{"gohard.yaml"}, d.Files...)
	if d.Vectors != "" {
		names = append(names, d.Vectors+".vhd")
	}
	for _, b := range d.Builds {
		names = append(names, b.Constraints)
	}
	for _, n := range names {
		if err := add(n, path.Join(d.Path, n)); err != nil {
			return nil, nil, err
		}
	}
	for _, t := range d.Trees {
		dir := filepath.Join(x.root, filepath.FromSlash(t.From))
		es, err := os.ReadDir(dir)
		if err != nil {
			return nil, nil, err
		}
		for _, e := range es {
			if e.IsDir() || slices.Contains(t.Omit, e.Name()) {
				continue
			}
			if err := add(path.Join(t.To, e.Name()),
				path.Join(t.From, e.Name())); err != nil {
				return nil, nil, err
			}
		}
	}
	return files, sortedKeys(files), nil
}

// inputsHash is the first lines of icesim.txt: a hash of the project
// files, and one of those from the trees. A tree that is not checked
// out (a pull request has not every submodule) has none; its commit is
// pinned.
func (d fpgaDesign) inputsHash(x *ctx) (own, trees string, err error) {
	hash := func(files map[string][]byte) string {
		h := sha256.New()
		for _, f := range sortedKeys(files) {
			fmt.Fprintf(h, "%s\n%d\n", f, len(files[f]))
			h.Write(files[f])
		}
		return hex.EncodeToString(h.Sum(nil))
	}
	bare := d
	bare.Trees = nil
	files, _, err := bare.projectFiles(x)
	if err != nil {
		return "", "", err
	}
	own = "inputs " + hash(files) + "\n"
	if len(d.Trees) == 0 || !d.present(x) {
		return own, "", nil
	}
	all, _, err := d.projectFiles(x)
	return own, "trees " + hash(all) + "\n", err
}

// present reports whether the trees are checked out.
func (d fpgaDesign) present(x *ctx) bool {
	for _, t := range d.Trees {
		es, err := os.ReadDir(filepath.Join(x.root,
			filepath.FromSlash(t.From)))
		if err != nil || len(es) == 0 {
			return false
		}
	}
	return true
}

// implCommand runs gohard impl in e and returns the record it writes,
// with the version of GoHard taken out, and the folder of the results.
func implCommand(e env.Env, root string, b fpgaBuild, frontend string,
	seed int,
) (*impl.Record, string, error) {
	var log bytes.Buffer
	e.Transport.Stdin = simenv.NewScript(nil)
	e.Transport.Stdout, e.Transport.Stderr = &log, &log
	out := root + "/" + impl.Dir + "/" + b.Name
	if code := cli.Run(context.Background(), e, []string{"impl",
		"--target", b.Name, "--frontend", frontend, "--seed",
		strconv.Itoa(seed)}); code != 0 {
		return nil, out, fmt.Errorf("gohard impl: exit %d: %s", code,
			tail(log.String()))
	}
	data, err := e.FS.ReadFile(out + "/" + impl.RecordFile)
	if err != nil {
		return nil, out, err
	}
	rec, err := impl.Unmarshal(data)
	if err != nil {
		return nil, out, err
	}
	part, err := impl.ParsePart(b.Part, b.Chip)
	if err != nil {
		return nil, out, err
	}
	if want := impl.Describe(part).Name; rec.Part.Name != want {
		return nil, out, fmt.Errorf("gohard.yaml builds %s for %s, "+
			"corpus.yaml for %s", b.Name, rec.Part.Name, want)
	}
	for _, t := range rec.Tools {
		if want := impl.Pinned[t.Name]; !strings.HasPrefix(t.Version,
			want) {
			return nil, out, fmt.Errorf("%s is version %s, not %s (the "+
				"recordings are made in nix develop .#fpga)", t.Name,
				t.Version, want)
		}
	}
	rec.Gohard = "oracle"
	return rec, out, nil
}

// commandBuild is recordBuild with the command.
func commandBuild(x *ctx, d fpgaDesign, b fpgaBuild, frontend string,
	seed int,
) (replay.Recording, *impl.Record, []byte, error) {
	none := replay.Recording{}
	files, order, err := d.projectFiles(x)
	if err != nil {
		return none, nil, nil, err
	}
	w, err := newWorkDir(files, order)
	if err != nil {
		return none, nil, nil, err
	}
	defer w.close()
	e := realenv.New(realenv.Options{Dir: w.dir})
	r := &replay.Recorder{Executor: e.Executor, FS: e.FS,
		Out:       impl.Dir + "/" + b.Name,
		CleanFile: impl.Normalize, CleanOutput: impl.NormalizeLog}
	e.Executor = r
	rec, out, err := implCommand(e, filepath.ToSlash(w.dir), b, frontend,
		seed)
	if err != nil {
		return none, nil, nil, err
	}
	bits, err := os.ReadFile(filepath.FromSlash(out + "/" +
		rec.Bitstream.Path))
	return r.Recording(), rec, bits, err
}

// commandReplay runs the command over a recording.
func commandReplay(x *ctx, d fpgaDesign, b fpgaBuild, recording []byte) (
	[]byte, error,
) {
	rec, err := replay.Decode(recording)
	if err != nil {
		return nil, err
	}
	files, _, err := d.projectFiles(x)
	if err != nil {
		return nil, err
	}
	e := simenv.New(simenv.Options{Dir: fpgaRoot,
		Files: rooted(files)}).Env()
	e.Executor = rec.Executor(e.FS)
	r, _, err := implCommand(e, fpgaRoot, b, d.Frontend, 1)
	if err != nil {
		return nil, err
	}
	return impl.Marshal(r)
}

func rooted(files map[string][]byte) map[string][]byte {
	out := map[string][]byte{}
	for _, n := range sortedKeys(files) {
		out[fpgaRoot+"/"+n] = files[n]
	}
	return out
}

// mappedHash is the hash of the netlist GoHard gives nextpnr, as in
// impl.Record.NetlistSHA256. No tool runs: nextpnr is a program that
// fails.
func mappedHash(x *ctx, d fpgaDesign, b fpgaBuild) (string, error) {
	files, _, err := d.projectFiles(x)
	if err != nil {
		return "", err
	}
	all := rooted(files)
	const place, pack = "/bin/nextpnr-ice40", "/bin/icepack"
	all[place], all[pack] = nil, nil // their versions are hashes
	e := simenv.New(simenv.Options{Dir: fpgaRoot, Files: all}).Env()
	var netlist []byte
	file := fpgaRoot + "/" + impl.Dir + "/" + b.Name + "/netlist.json"
	stop := func(_ context.Context, c env.Command) (env.Result, error) {
		if len(c.Args) > 2 {
			netlist, _ = e.FS.ReadFile(file)
		}
		return env.Result{ExitCode: 1}, nil
	}
	e.Executor = simenv.NewExecutor([]string{"/bin"},
		map[string]simenv.Program{place: stop, pack: stop})
	_, _, err = implCommand(e, fpgaRoot, b, d.Frontend, 1)
	if netlist == nil {
		return "", fmt.Errorf("no netlist for nextpnr: %w", err)
	}
	h := sha256.Sum256(impl.Normalize(netlist))
	return hex.EncodeToString(h[:]), nil
}

// checkSlow compares what a design whose build is not replayed gives
// nextpnr with its record.
func checkSlow(x *ctx, d fpgaDesign, b fpgaBuild, record []byte) error {
	r, err := impl.Unmarshal(record)
	if err != nil || !d.present(x) {
		return err
	}
	got, err := mappedHash(x, d, b)
	if err != nil {
		return err
	}
	if got != r.NetlistSHA256 {
		return errors.New("the netlist changed since it was recorded")
	}
	return nil
}

// fmaxSection records how fast and how large the netlists of GoHard are
// beside those of GHDL and Yosys (#107): both front ends of gohard impl
// with the same constraints, each placed with the seeds 1 to `seeds`.
var fmaxSection = &section{
	name: "fmax",
	targets: fpgaTargets("fmax_sha256", func(d fpgaDesign) []string {
		if d.Seeds == 0 {
			return nil
		}
		return []string{"fmax.txt"}
	}),
	record: func(x *ctx, _ *toolset, t target) ([]goldenFile, error) {
		d := x.fpga(t.Ref.Name)
		var out strings.Builder
		for _, b := range d.Builds {
			if err := recordFmax(x, d, b, &out); err != nil {
				return nil, fmt.Errorf("%s: %w", b.Name, err)
			}
		}
		probs := checkFmax(x, d, out.String())
		for _, p := range probs {
			fmt.Fprintln(os.Stderr, "oracle:", d.Name, p)
		}
		return []goldenFile{{"fmax.txt", []byte(out.String())}}, nil
	},
	check: func(x *ctx, t target, golden []goldenFile) []string {
		return checkFmax(x, x.fpga(t.Ref.Name), string(golden[0].Data))
	},
}

func recordFmax(x *ctx, d fpgaDesign, b fpgaBuild,
	out *strings.Builder,
) error {
	for _, fe := range []string{d.Frontend, "ghdl"} {
		var mhz []float64
		var first *impl.Record
		nets, traced := 0, 0
		for seed := 1; seed <= d.Seeds; seed++ {
			_, r, _, err := commandBuild(x, d, b, fe, seed)
			if err != nil {
				return fmt.Errorf("%s, seed %d: %w", fe, seed, err)
			}
			if first == nil {
				first = r
			}
			if len(r.Clocks) != 1 {
				return fmt.Errorf("%d clocks", len(r.Clocks))
			}
			mhz = append(mhz, r.Clocks[0].AchievedMHz)
			for _, p := range r.CriticalPaths {
				for _, h := range p.Hops {
					if h.Net == "" {
						continue
					}
					nets++
					if len(h.Spans) > 0 && !h.Approximate {
						traced++
					}
				}
			}
		}
		slices.Sort(mhz)
		fmt.Fprintf(out, "%s %s netlist %s cells %s seeds 1-%d MHz "+
			"median %.2f min %.2f max %.2f nets %d with source %d\n",
			b.Name, fe, first.NetlistSHA256, cellCounts(first), d.Seeds,
			mhz[len(mhz)/2], mhz[0], mhz[len(mhz)-1], nets, traced)
	}
	return nil
}

// cellCounts is LUTs/registers/carries/RAMs/DSPs.
func cellCounts(r *impl.Record) string {
	var c [5]int
	for _, k := range r.Cells {
		for i, p := range []string{"SB_LUT4", "SB_DFF", "SB_CARRY",
			"SB_RAM40_4K", "SB_MAC16"} {
			if strings.HasPrefix(k.Type, p) {
				c[i] += k.Count
			}
		}
	}
	return fmt.Sprintf("%d/%d/%d/%d/%d", c[0], c[1], c[2], c[3], c[4])
}

var fmaxLine = regexp.MustCompile(`(?m)^(\S+) (\S+) netlist (\S+) ` +
	`cells (\d+)/(\d+)/(\d+)/(\d+)/(\d+) seeds 1-(\d+) MHz ` +
	`median (\S+) min \S+ max \S+ nets (\d+) with source (\d+)$`)

// checkFmax requires the recording to be of the recorded builds and the
// gates of #107 to hold: at most 15 % more LUTs, no more registers, as
// many RAMs, 0.85 of the clock rate and more than 12 MHz, and a place
// in the VHDL for every net of the critical paths.
func checkFmax(x *ctx, d fpgaDesign, golden string) []string {
	lines := fmaxLine.FindAllStringSubmatch(golden, -1)
	if len(lines) != 2*len(d.Builds) {
		return []string{"fmax.txt does not have two lines for each " +
			"build: " + rerun}
	}
	var probs []string
	for i, b := range d.Builds {
		own, base := lines[2*i], lines[2*i+1]
		bad := func(format string, args ...any) {
			probs = append(probs, b.Name+": "+fmt.Sprintf(format,
				args...))
		}
		record, err := readRepo(x.root, path.Join(d.Path, "golden",
			recordName(b)))
		if err != nil {
			bad("%v", err)
			continue
		}
		r, err := impl.Unmarshal(record)
		if err != nil {
			bad("%v", err)
			continue
		}
		if own[1] != b.Name || own[2] != d.Frontend ||
			base[1] != b.Name || base[2] != "ghdl" ||
			own[3] != r.NetlistSHA256 ||
			own[9] != strconv.Itoa(d.Seeds) || own[9] != base[9] {
			bad("fmax.txt is of another netlist: %s", rerun)
			continue
		}
		n := func(s string) (v float64) {
			_, _ = fmt.Sscan(s, &v) // 0 fails the check
			return v
		}
		if n(own[10]) < 0.85*n(base[10]) || n(own[10]) < 12 {
			bad("%s MHz, %s with Yosys", own[10], base[10])
		}
		if n(own[4]) > 1.15*n(base[4]) ||
			n(own[5]) > n(base[5]) || own[7] != base[7] {
			bad("more cells than with Yosys")
		}
		if own[11] != own[12] || own[11] == "0" {
			bad("%s of %s nets of the critical paths have a source",
				own[12], own[11])
		}
	}
	return probs
}

// recordSlice compares the decoded bitstreams with GoHard's simulator:
// that of the recorded build in the way of the other designs, those of
// more placements, and some with a fault, which must be noticed. The
// vectors are not kept, only their hash.
func recordSlice(x *ctx, d fpgaDesign) ([]goldenFile, error) {
	own, trees, err := d.inputsHash(x)
	if err != nil {
		return nil, err
	}
	vec, err := simVectors(x, d)
	if err != nil {
		return nil, err
	}
	v, err := sliceVectors(vec)
	if err != nil {
		return nil, err
	}
	want := ""
	if p := d.UART; p.Port != "" {
		if want, err = v.Text(v.Wanted(), p.Port, p.Clocks); err != nil {
			return nil, err
		}
	}
	var out strings.Builder
	out.WriteString(own + trees)
	h := sha256.Sum256(vec)
	vectors := hex.EncodeToString(h[:])
	for _, b := range d.Builds {
		part, err := impl.ParsePart(b.Part, b.Chip)
		if err != nil {
			return nil, err
		}
		dev, err := icebox.Database(part.Device)
		if err != nil {
			return nil, err
		}
		pcf, err := readRepo(x.root, path.Join(d.Path, b.Constraints))
		if err != nil {
			return nil, err
		}
		run := func(seed int) error {
			_, r, bits, err := commandBuild(x, d, b, d.Frontend, seed)
			if err != nil {
				return fmt.Errorf("%s: %w", b.Name, err)
			}
			w, err := newWorkDir(nil, nil)
			if err != nil {
				return err
			}
			defer w.close()
			e := realenv.New(realenv.Options{Dir: w.dir})
			j := icebox.Job{Dir: w.dir, Bitstream: bits, PCF: pcf,
				Device: dev, Package: part.Package, Top: d.Top,
				Vectors: v}
			res, err := icebox.Run(context.Background(), e, j)
			if err != nil {
				return fmt.Errorf("%s: %w", b.Name, err)
			}
			if res.Mismatches > 0 {
				return fmt.Errorf("%s, seed %d: the bitstream "+
					"differs from the simulator: %s", b.Name, seed,
					strings.Join(res.Report, "; "))
			}
			out.WriteString(sliceLine(b, seed, r.NetlistSHA256,
				r.Bitstream.SHA256, vectors, len(v.Rows)))
			if p := d.UART; p.Port != "" {
				text, err := v.Text(res.Out, p.Port, p.Clocks)
				if err != nil {
					return fmt.Errorf("%s: %s sends %q: %w", b.Name,
						p.Port, text, err)
				}
				if text != want {
					return fmt.Errorf("%s: %s sends %q, not %q",
						b.Name, p.Port, text, want)
				}
				fmt.Fprintf(&out, "%s seed %d %s %q\n", b.Name, seed,
					p.Port, text)
			}
			if seed > 1 || d.Faults == 0 {
				return nil
			}
			in, err := icebox.RunFaults(context.Background(), e, j,
				d.Faults)
			if err != nil {
				return fmt.Errorf("%s: %w", b.Name, err)
			}
			if len(in.Missed) > 0 && !d.Slow {
				return fmt.Errorf("%s: faults not noticed: %s",
					b.Name, strings.Join(in.Missed, ", "))
			}
			fmt.Fprintf(&out, "%s seed %d faults %d noticed %d\n",
				b.Name, seed, in.All, in.All-len(in.Missed))
			for _, m := range in.Missed {
				fmt.Fprintf(&out, "%s seed %d missed %s\n", b.Name, seed,
					m)
			}
			return nil
		}
		for seed := 1; seed <= max(d.Placements, 1); seed++ {
			if err := run(seed); err != nil {
				return nil, err
			}
		}
	}
	return []goldenFile{{"icesim.txt", []byte(out.String())}}, nil
}

// sliceVectors reads vectors and refuses those that leave a port at one
// value: a wrong address line of a memory would not show.
func sliceVectors(text []byte) (*icebox.Vectors, error) {
	v, err := icebox.ParseVectors(text)
	if err != nil {
		return nil, err
	}
	if c := v.Constant(); len(c) > 0 {
		return nil, fmt.Errorf("the vectors never change %s",
			strings.Join(c, ", "))
	}
	return v, nil
}

func sliceLine(b fpgaBuild, seed int, netlist, bitstream, vectors string,
	cycles int,
) string {
	return fmt.Sprintf("%s seed %d netlist %s bitstream %s vectors %s "+
		"cycles %d mismatches 0\n", b.Name, seed, netlist, bitstream,
		vectors, cycles)
}

var sliceVerdict = regexp.MustCompile(`(?m)^(\S+) seed (\d+) netlist ` +
	`(\S+) bitstream (\S+) vectors (\S+) cycles (\d+) mismatches 0$`)

// checkSlice requires the verdicts to be of the current sources, of the
// vectors that the simulator gives now and of the recorded netlist and
// bitstream. The vectors of a slow design are not made again.
func checkSlice(x *ctx, d fpgaDesign, golden goldenFile) []string {
	text := string(golden.Data)
	own, trees, err := d.inputsHash(x)
	if err != nil {
		return []string{err.Error()}
	}
	if !strings.HasPrefix(text, own+trees) {
		return []string{"icesim.txt is of other sources: " + rerun}
	}
	found := map[string][]string{}
	for _, m := range sliceVerdict.FindAllStringSubmatch(text, -1) {
		found[m[1]+" "+m[2]] = m
	}
	vectors, cycles := "", ""
	if !d.Slow {
		vec, err := simVectors(x, d)
		if err != nil {
			return []string{err.Error()}
		}
		v, err := sliceVectors(vec)
		if err != nil {
			return []string{err.Error()}
		}
		h := sha256.Sum256(vec)
		vectors = hex.EncodeToString(h[:])
		cycles = strconv.Itoa(len(v.Rows))
	}
	var probs []string
	for _, b := range d.Builds {
		record, err := readRepo(x.root, path.Join(d.Path, "golden",
			recordName(b)))
		if err != nil {
			return []string{err.Error()}
		}
		r, err := impl.Unmarshal(record)
		if err != nil {
			return []string{err.Error()}
		}
		for seed := 1; seed <= max(d.Placements, 1); seed++ {
			m := found[fmt.Sprint(b.Name, " ", seed)]
			if len(m) == 0 || m[3] != r.NetlistSHA256 ||
				seed == 1 && m[4] != r.Bitstream.SHA256 ||
				!d.Slow && (m[5] != vectors || m[6] != cycles) {
				probs = append(probs, fmt.Sprintf("%s, seed %d: "+
					"icesim.txt has no verdict of this netlist and "+
					"these vectors: %s", b.Name, seed, rerun))
			}
		}
		var all, seen int
		at := strings.Index(text, "\n"+b.Name+" seed 1 faults ")
		if at >= 0 {
			// Numbers that are not there stay 0, which fails below.
			_, _ = fmt.Sscanf(text[at+1:],
				b.Name+" seed 1 faults %d noticed %d", &all, &seen)
		}
		if d.Faults > 0 && (seen == 0 || seen < all && !d.Slow) {
			probs = append(probs, fmt.Sprintf("%s: %d of %d faults "+
				"noticed: %s", b.Name, seen, all, rerun))
		}
	}
	return probs
}

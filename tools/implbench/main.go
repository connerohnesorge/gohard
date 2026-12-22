// Command implbench measures gohard impl --incremental (#89). For each
// scripted edit of a design of testdata/fpga (edits.go) it builds the
// edited design in full and from the build before the edit, and checks:
//
//   - N: the wall time of the incremental nextpnr run, at most 6 s on the
//     HX8K design;
//   - M: the wall time of gohard impl --incremental, from the saved file
//     to the record that the editor shows, at most 25 s;
//   - Correctness: both bitstreams, decoded by tools/icesim, do what
//     GoHard's simulator says for at least 5000 cycles, and the bitstream
//     from before the edit does not;
//   - Quality: the incremental build loses at most 5 % fmax;
//   - Determinism: the same incremental run again gives the same bytes.
//
// With -ecp5 it measures an LFE5U-25F that is 42 % full instead. There
// is no decoder for its bitstreams, so only the placed netlist is
// compared. With -stress it takes random cells out of what a build
// before says, which breaks carry chains and shared tiles anywhere, and
// checks that nextpnr still finishes with the same netlist.
//
// It is developer-only: it needs the tools of the .#fpga shell, a gohard
// binary, and most of an hour:
//
//	go run ./tools/implbench -gohard ./gohard -work /tmp/implbench
//
// Wall times mean little on a busy machine, so the load and the CPU time
// are printed too. It exits 1 when a result is wrong or differs from run
// to run; a missed time or fmax only shows in the summary.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/cli"
	"github.com/connerohnesorge/gohard/v2/internal/env/realenv"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/tools/icesim/icebox"
)

const minCycles = "0 to 5099"

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type bench struct {
	gohard, work string
	frontend     string
	runs         int
	out          io.Writer
	rows         []row
}

// row is the measurement of one edit.
type row struct {
	group, edit             string
	n, nCPU, m, full, fullN time.Duration
	kept                    impl.Incremental
	fmax, fullFmax          float64
	bad                     []string
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("implbench", flag.ContinueOnError)
	fs.SetOutput(stderr)
	b := bench{out: stdout}
	fs.StringVar(&b.gohard, "gohard", "", "the gohard binary")
	fs.StringVar(&b.work, "work", "", "an empty folder for the builds")
	fs.IntVar(&b.runs, "runs", 5, "incremental runs that must agree, "+
		"for the first edit of a design")
	fs.StringVar(&b.frontend, "frontend", "auto", "the --frontend of "+
		"gohard impl")
	only := fs.String("only", "", "only the edits with this in "+
		"DESIGN/TARGET/NAME")
	trellis := fs.Bool("ecp5", false, "measure the ECP5 instead")
	stress := fs.Int("stress", 0, "break the locks of each small "+
		"design in this many ways instead")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if b.gohard == "" || b.work == "" {
		fmt.Fprintln(stderr, "implbench: -gohard and -work are needed")
		return 2
	}
	var err error
	if b.gohard, err = filepath.Abs(b.gohard); err == nil {
		b.work, err = filepath.Abs(b.work)
	}
	if *stress > 0 {
		if err == nil {
			err = b.stress(*stress)
		}
		if err != nil {
			fmt.Fprintln(stderr, "implbench:", err)
			return 1
		}
		return 0
	}
	gs := groups
	if *trellis {
		gs = []group{ecp5}
	}
	for _, g := range gs {
		g.Edits = slices.DeleteFunc(slices.Clone(g.Edits),
			func(e edit) bool {
				return !strings.Contains(g.Design+"/"+g.Target+"/"+
					e.Name, *only)
			})
		if err == nil && len(g.Edits) > 0 {
			err = b.group(g)
		}
	}
	if err != nil {
		fmt.Fprintln(stderr, "implbench:", err)
		return 2
	}
	return b.summary()
}

// group builds the design as it is, then with each edit.
func (b *bench) group(g group) error {
	src := filepath.Join("testdata", "fpga", g.Design)
	base := filepath.Join(b.work, g.Design+"-"+g.Target)
	if err := copyDir(base, src); err != nil {
		return err
	}
	if _, err := b.impl(base, g); err != nil {
		return err
	}
	for i, e := range g.Edits {
		r, err := b.edit(g, base, e, i)
		if err != nil {
			return fmt.Errorf("%s/%s, %s: %w", g.Design, g.Target,
				e.Name, err)
		}
		b.rows = append(b.rows, r)
		b.print(r)
	}
	return nil
}

func (b *bench) edit(g group, base string, e edit, i int) (row, error) {
	r := row{group: g.Design + "/" + g.Target, edit: e.Name}
	dir := func(kind string) string { return base + "-" + kind }
	apply := func(d string) error {
		name := filepath.Join(d, e.File)
		text, err := os.ReadFile(name)
		if err != nil {
			return err
		}
		if n := bytes.Count(text, []byte(e.Old)); n != 1 {
			return fmt.Errorf("%q is %d times in %s", e.Old, n, e.File)
		}
		return os.WriteFile(name, bytes.Replace(text, []byte(e.Old),
			[]byte(e.New), 1), 0o644)
	}
	for _, d := range []string{dir("full"), dir("inc")} {
		if err := copyDir(d, base); err != nil {
			return r, err
		}
		if err := apply(d); err != nil {
			return r, err
		}
	}
	var err error
	if r.full, err = b.impl(dir("full"), g); err != nil {
		return r, err
	}
	if r.m, err = b.impl(dir("inc"), g,
		"--incremental"); err != nil {
		return r, err
	}
	full, err := record(dir("full"), g.Target)
	if err != nil {
		return r, err
	}
	inc, err := record(dir("inc"), g.Target)
	if err != nil {
		return r, err
	}
	r.kept = *inc.Incremental
	// A design whose registers are all in a DSP block has no fmax.
	if len(inc.Clocks) > 0 && len(full.Clocks) > 0 {
		r.fmax, r.fullFmax = inc.Clocks[0].AchievedMHz,
			full.Clocks[0].AchievedMHz
	}

	// nextpnr alone, again: its time, and the same bytes.
	runs := 1
	if i == 0 {
		runs = b.runs
		if r.fullN, _, err = b.again(dir("full"), g.Target,
			&r); err != nil {
			return r, err
		}
	}
	for range runs {
		n, cpu, err := b.again(dir("inc"), g.Target, &r)
		if err != nil {
			return r, err
		}
		if r.n == 0 || n < r.n {
			r.n, r.nCPU = n, cpu
		}
	}
	same, err := sameNetlist(dir("full"), dir("inc"), g.Target)
	if err != nil {
		return r, err
	}
	if !same {
		r.bad = append(r.bad, "another netlist was placed")
	}
	if g.Testbench == "" {
		return r, nil
	}
	vec, err := vectors(dir("inc"), g)
	if err != nil {
		return r, err
	}
	for _, c := range []struct {
		dir   string
		right bool
	}{{dir("inc"), true}, {dir("full"), true}, {base, e.Same}} {
		res, err := check(c.dir, g, vec)
		if err != nil {
			return r, err
		}
		if res.Cycles < 5000 {
			return r, fmt.Errorf("only %d cycles", res.Cycles)
		}
		if (res.Mismatches == 0) != c.right {
			r.bad = append(r.bad, fmt.Sprintf("%s: %d mismatches in %d "+
				"cycles", filepath.Base(c.dir), res.Mismatches,
				res.Cycles))
		}
	}
	return r, nil
}

// impl runs gohard impl. A clock that misses its constraint is no
// failure here, but then there has to be a new record.
func (b *bench) impl(dir string, g group, more ...string) (time.Duration,
	error,
) {
	if g.Generic != "" {
		more = append(more, "--generic", g.Generic)
	}
	name := filepath.Join(dir, impl.Dir, g.Target, "record.json")
	before, _ := os.ReadFile(name)
	args := append([]string{"impl", "--target", g.Target, "--frontend",
		b.frontend}, more...)
	d, _, err := command(dir, b.gohard, args...)
	if err != nil {
		after, bad := os.ReadFile(name)
		if bad == nil && !bytes.Equal(before, after) {
			return d, nil
		}
	}
	return d, err
}

// stress takes one in fifteen of the cells out of lock.txt, others each
// time, and runs nextpnr with the rest.
func (b *bench) stress(ways int) error {
	for _, g := range []group{{Design: "slow", Target: "up5k"},
		{Design: "slow", Target: "ecp5"},
		{Design: "tally", Target: "hx1k"},
		{Design: "tally", Target: "ecp5"},
		{Design: "mac", Target: "up5k"}} {
		dir := filepath.Join(b.work, "stress-"+g.Design+"-"+g.Target)
		err := copyDir(dir, filepath.Join("testdata", "fpga", g.Design))
		for _, more := range [][]string{nil, {"--incremental"}} {
			if err == nil {
				_, err = b.impl(dir, g, more...)
			}
		}
		if err != nil {
			return err
		}
		out := filepath.Join(dir, impl.Dir, g.Target)
		if err := copyDir(dir+"-was", dir); err != nil {
			return err
		}
		lock := filepath.Join(out, "lock.txt")
		text, err := os.ReadFile(lock)
		if err != nil {
			return err
		}
		// However little is left, it is locked.
		place := filepath.Join(out, "lock_place.py")
		py, err := os.ReadFile(place)
		if err != nil {
			return err
		}
		limit := fmt.Sprintf("LIMIT = %g\n", impl.MaxChanged)
		if err := os.WriteFile(place, bytes.Replace(py, []byte(limit),
			[]byte("LIMIT = 1\n"), 1), 0o644); err != nil {
			return err
		}
		least := 1 << 30
		for way := range ways {
			var some []byte
			r := uint64(way + 1)
			for line := range bytes.Lines(text) {
				r = r*6364136223846793005 + 1442695040888963407
				if line[0] != 'c' || r>>33%15 > 0 {
					some = append(some, line...)
				}
			}
			if err := os.WriteFile(lock, some, 0o644); err != nil {
				return err
			}
			log, err := b.nextpnr(dir, g.Target)
			if err != nil {
				return fmt.Errorf("%s/%s, way %d: %w", g.Design,
					g.Target, way, err)
			}
			if m := kept.FindSubmatch(log); m != nil {
				n, _ := strconv.Atoi(string(m[1]))
				least = min(least, n)
			}
			same, err := sameNetlist(dir, dir+"-was", g.Target)
			if err != nil {
				return err
			}
			if !same {
				return fmt.Errorf("%s/%s, way %d: another netlist was "+
					"placed", g.Design, g.Target, way)
			}
		}
		fmt.Fprintf(b.out, "%s/%s: %d broken locks, all placed and "+
			"routed, at least %d cells kept\n", g.Design, g.Target,
			ways, least)
	}
	return nil
}

var kept = regexp.MustCompile(`gohard: kept (\d+) of`)

// nextpnr runs the nextpnr command of a build again.
func (b *bench) nextpnr(dir, target string) ([]byte, error) {
	rec, err := record(dir, target)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(rec.Commands, func(c []string) bool {
		return strings.HasPrefix(c[0], "nextpnr")
	})
	c := exec.Command(rec.Commands[i][0], rec.Commands[i][1:]...)
	c.Dir = dir
	log, err := c.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("nextpnr: %w\n%s", err, log)
	}
	return log, nil
}

// again runs the nextpnr command of a build once more and compares what
// it writes.
func (b *bench) again(dir, target string, r *row) (time.Duration,
	time.Duration, error,
) {
	rec, err := record(dir, target)
	if err != nil {
		return 0, 0, err
	}
	i := slices.IndexFunc(rec.Commands, func(c []string) bool {
		return strings.HasPrefix(c[0], "nextpnr")
	})
	c := rec.Commands[i]
	out := filepath.Join(dir, impl.Dir, target)
	was, err := outputs(out)
	if err != nil {
		return 0, 0, err
	}
	wall, cpu, err := command(dir, c[0], c[1:]...)
	if err != nil {
		return 0, 0, err
	}
	now, err := outputs(out)
	if err != nil {
		return 0, 0, err
	}
	if !bytes.Equal(was, now) {
		r.bad = append(r.bad, filepath.Base(dir)+
			": nextpnr wrote other bytes the second time")
	}
	return wall, cpu, nil
}

// outputs is the routed design, whatever the family calls it.
func outputs(dir string) ([]byte, error) {
	for _, n := range []string{"design.asc", "design.config"} {
		b, err := os.ReadFile(filepath.Join(dir, n))
		if !errors.Is(err, os.ErrNotExist) {
			return b, err
		}
	}
	return nil, errors.New("no routed design in " + dir)
}

func command(dir, name string, args ...string) (wall, cpu time.Duration,
	err error,
) {
	c := exec.Command(name, args...)
	c.Dir = dir
	start := time.Now()
	out, err := c.CombinedOutput()
	wall = time.Since(start)
	if err != nil {
		return wall, 0, fmt.Errorf("%s %s: %w\n%s", name,
			strings.Join(args, " "), err, out)
	}
	return wall, c.ProcessState.UserTime() +
		c.ProcessState.SystemTime(), nil
}

func record(dir, target string) (*impl.Record, error) {
	b, err := os.ReadFile(filepath.Join(dir, impl.Dir, target,
		impl.RecordFile))
	if err != nil {
		return nil, err
	}
	return impl.Unmarshal(b)
}

// sameNetlist compares the cells of two placed designs, with their
// types, parameters and connections, by name.
func sameNetlist(a, b, target string) (bool, error) {
	x, err := logic(filepath.Join(a, impl.Dir, target, "placed.json"))
	if err != nil {
		return false, err
	}
	y, err := logic(filepath.Join(b, impl.Dir, target, "placed.json"))
	return reflect.DeepEqual(x, y), err
}

type cell struct {
	Type        string            `json:"type"`
	Parameters  map[string]any    `json:"parameters"`
	Directions  map[string]string `json:"port_directions"`
	Connections map[string][]any  `json:"connections"`
	// drivers is the driving pin of each input.
	drivers map[string]string
}

func logic(name string) (map[string]cell, error) {
	data, err := os.ReadFile(name)
	if err != nil {
		return nil, err
	}
	var d struct {
		Modules map[string]struct {
			Cells map[string]cell `json:"cells"`
		} `json:"modules"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return nil, err
	}
	if len(d.Modules) != 1 {
		return nil, fmt.Errorf("%s: %d modules", name, len(d.Modules))
	}
	out := map[string]cell{}
	cells := d.Modules[slices.Sorted(maps.Keys(d.Modules))[0]].Cells
	driver := map[string]string{}
	names := slices.Sorted(maps.Keys(cells))
	for _, n := range names {
		c := cells[n]
		for _, p := range slices.Sorted(maps.Keys(c.Connections)) {
			for _, x := range c.Connections[p] {
				if c.Directions[p] == "output" {
					driver[fmt.Sprint(x)] = n + "." + p
				}
			}
		}
	}
	for _, n := range names {
		c := cells[n]
		c.drivers = map[string]string{}
		for _, p := range slices.Sorted(maps.Keys(c.Connections)) {
			for _, x := range c.Connections[p] {
				if c.Directions[p] != "output" {
					c.drivers[p] += " " + driver[fmt.Sprint(x)]
				}
			}
		}
		c.Connections = nil // the numbers depend on the order
		out[n] = c
	}
	return out, nil
}

// vectors simulates the testbench of the design in dir.
func vectors(dir string, g group) (*icebox.Vectors, error) {
	files := map[string][]byte{}
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	for _, e := range es {
		if e.IsDir() {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		if e.Name() == g.Testbench+".vhd" {
			if !bytes.Contains(b, []byte(g.Cycles)) {
				return nil, fmt.Errorf("no %q in %s", g.Cycles, e.Name())
			}
			b = bytes.Replace(b, []byte(g.Cycles), []byte(minCycles), 1)
		}
		files["/w/"+e.Name()] = b
	}
	e := simenv.New(simenv.Options{Dir: "/w", Files: files}).Env()
	if code := cli.Run(context.Background(), e, []string{"check",
		"--sim", "--tb", g.Testbench}); code != 0 {
		return nil, fmt.Errorf("gohard check --sim: exit %d", code)
	}
	ds, err := e.FS.ReadDir("/w/.gohard/run")
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		b, err := e.FS.ReadFile("/w/.gohard/run/" + d.Name() + "/" +
			g.Design + ".vec")
		if err == nil {
			return icebox.ParseVectors(b)
		}
	}
	return nil, errors.New("the testbench wrote no vectors")
}

// check runs the bitstream of the build in dir on the vectors.
func check(dir string, g group, v *icebox.Vectors) (icebox.Result, error) {
	var none icebox.Result
	rec, err := record(dir, g.Target)
	if err != nil {
		return none, err
	}
	j := icebox.Job{Package: rec.Part.Package, Top: g.Design, Vectors: v}
	if j.Device, err = icebox.Database(rec.Part.Device); err != nil {
		return none, err
	}
	if j.Bitstream, err = os.ReadFile(filepath.Join(dir, impl.Dir,
		g.Target, rec.Bitstream.Path)); err != nil {
		return none, err
	}
	if j.PCF, err = os.ReadFile(filepath.Join(dir,
		g.Target+".pcf")); err != nil {
		return none, err
	}
	if j.Dir, err = os.MkdirTemp("", "implbench"); err != nil {
		return none, err
	}
	defer os.RemoveAll(j.Dir)
	return icebox.Run(context.Background(), realenv.New(
		realenv.Options{}), j)
}

func copyDir(to, from string) error {
	if err := os.RemoveAll(to); err != nil {
		return err
	}
	return os.CopyFS(to, os.DirFS(from))
}

func seconds(d time.Duration) string {
	return fmt.Sprintf("%.1f", d.Seconds())
}

func load() string {
	b, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "?"
	}
	s, _, _ := strings.Cut(string(b), " ")
	return s
}

func (r row) loss() float64 {
	if r.fullFmax == 0 {
		return 0
	}
	return 100 * (r.fullFmax - r.fmax) / r.fullFmax
}

func (b *bench) print(r row) {
	if len(b.rows) == 1 {
		fmt.Fprintln(b.out, "design/target | edit | cells kept | arcs "+
			"kept | N s (CPU s) | M s | full s | fmax full, inc "+
			"(loss %) | load | wrong")
	}
	kept := r.kept.Full
	if kept == "" {
		kept = fmt.Sprintf("%d/%d | %d/%d", r.kept.CellsKept,
			r.kept.Cells, r.kept.ArcsKept, r.kept.Arcs)
	} else {
		kept = "full: " + kept + " |"
	}
	full := seconds(r.full)
	if r.fullN > 0 {
		full += " (nextpnr " + seconds(r.fullN) + ")"
	}
	fmt.Fprintf(b.out, "%s | %s | %s | %s (%s) | %s | %s | %.2f, %.2f "+
		"(%.1f) | %s | %s\n", r.group, r.edit, kept, seconds(r.n),
		seconds(r.nCPU), seconds(r.m), full, r.fullFmax, r.fmax, r.loss(),
		load(), strings.Join(r.bad, "; "))
}

func (b *bench) summary() int {
	var n, m time.Duration
	var losses []float64
	wrong, full, slow := 0, 0, 0
	for _, r := range b.rows {
		n, m = max(n, r.n), max(m, r.m)
		if len(r.bad) > 0 {
			wrong++
		}
		// A full build loses nothing, which says nothing.
		if r.kept.Full != "" {
			full++
		} else if r.fullFmax > 0 {
			losses = append(losses, r.loss())
		}
		if r.loss() > 5 {
			slow++
		}
	}
	if len(b.rows) == 0 {
		fmt.Fprintln(b.out, "no edits")
		return 2
	}
	slices.Sort(losses)
	fmt.Fprintf(b.out, "%d edits, %d wrong, %d built in full; N at most "+
		"%s s, M at most %s s", len(b.rows), wrong, full, seconds(n),
		seconds(m))
	if len(losses) > 0 {
		fmt.Fprintf(b.out, "; fmax loss of the others median %.1f %%, "+
			"worst %.1f %%, %d above 5 %%", losses[len(losses)/2],
			losses[len(losses)-1], slow)
	}
	fmt.Fprintln(b.out)
	if wrong > 0 {
		return 1
	}
	return 0
}

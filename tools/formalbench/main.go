// Command formalbench runs the formal engine (#85) on every AIGER file
// of a directory and prints a Markdown table: the verdict, the time and
// the check of the trace or certificate, next to ABC's when -abc names
// the program. It is a developer tool; nothing in CI runs it.
//
//	go run ./tools/formalbench [-depth 0] [-seconds 60] [-p 4]
//	    [-engines bmc,k-induction,pdr] [-check=true]
//	    [-abc yosys-abc] [-out DIR] [-cpuprofile FILE] DIR...
//
// With -out it writes each trace as an AIGER witness (NAME.wit, which
// aigsim -c reads), each certificate (NAME.proof) and each model as
// ASCII AIGER (NAME.aag) to that directory.
//
// With -depth N only BMC runs, to N steps: the on-save tier. The step
// budget is what bounds the engine; -seconds is a secondary guard that
// stops a file between rounds. Each file runs in this process, one
// after the other. The exit code is 1 when a verdict contradicts ABC's
// or does not pass its check. The set of #85 is eleven files of
// https://fmv.jku.at/hwmcc20/hwmcc20benchmarks.tar.xz, listed in
// docs/formal-engine.md; the files are not in the repository.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"runtime/pprof"
	"slices"
	"strings"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/aig"
	"github.com/connerohnesorge/gohard/v2/internal/formal/mc"
	"github.com/connerohnesorge/gohard/v2/internal/formal/proof"
)

// pool runs jobs on goroutines, as realenv does for the real program.
type pool struct{}

func (pool) Run(limit, n int, job func(i int)) {
	sem := make(chan struct{}, max(limit, 1))
	for i := range n {
		sem <- struct{}{}
		go func() {
			defer func() { <-sem }()
			job(i)
		}()
	}
	for range cap(sem) {
		sem <- struct{}{}
	}
}

type bench struct {
	opts    mc.Options
	seconds int
	check   bool
	abc     string
	out     string
	times   []time.Duration
	solved  int
	abcOK   int
	wrong   int
}

func main() {
	depth := flag.Int("depth", 0, "only BMC, to this many steps")
	seconds := flag.Int("seconds", 60, "time guard per file")
	p := flag.Int("p", 4, "engines that run at once")
	budget := flag.Int64("budget", 1<<62, "steps per engine")
	engines := flag.String("engines", "", "engines, comma-separated")
	check := flag.Bool("check", true, "check the certificates")
	abc := flag.String("abc", "", "ABC to compare with")
	out := flag.String("out", "", "write traces and proofs here")
	prof := flag.String("cpuprofile", "", "write a CPU profile here")
	flag.Parse()
	b := &bench{seconds: *seconds, check: *check, abc: *abc, out: *out,
		opts: mc.Options{Depth: *depth, Budget: *budget, Limit: *p,
			Jobs: env.Jobs(pool{})}}
	if *depth > 0 {
		b.opts.Engines = []mc.Engine{mc.BMC}
	}
	for _, e := range []mc.Engine{mc.BMC, mc.KInduction, mc.PDR} {
		if slices.Contains(strings.Split(*engines, ","), e.String()) {
			b.opts.Engines = append(b.opts.Engines, e)
		}
	}
	if *prof != "" {
		f, err := os.Create(*prof)
		if err != nil {
			fatal(err)
		}
		if err := pprof.StartCPUProfile(f); err != nil {
			fatal(err)
		}
	}
	files, err := find(flag.Args())
	if err != nil {
		fatal(err)
	}
	fmt.Printf("load average before: %s\n\n", load())
	fmt.Println("| file | ANDs / latches | verdict | engine | steps | " +
		"time | check | ABC |")
	fmt.Println("|---|---|---|---|---|---|---|---|")
	for _, f := range files {
		if err := b.run(f); err != nil {
			fmt.Printf("| %s | | error: %v |\n", filepath.Base(f), err)
			b.wrong++
		}
	}
	pprof.StopCPUProfile()
	b.summary(len(files))
	if b.wrong > 0 {
		os.Exit(1)
	}
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "formalbench:", err)
	os.Exit(2)
}

func load() string {
	data, err := os.ReadFile("/proc/loadavg")
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(data))
}

func find(args []string) ([]string, error) {
	var files []string
	for _, a := range args {
		err := filepath.WalkDir(a, func(p string, d fs.DirEntry,
			err error) error {
			if ext := filepath.Ext(p); err == nil && !d.IsDir() &&
				(ext == ".aig" || ext == ".aag") {
				files = append(files, p)
			}
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	return files, nil
}

func (b *bench) run(file string) error {
	data, err := os.ReadFile(file)
	if err != nil {
		return err
	}
	debug.FreeOSMemory()
	start := time.Now()
	g, err := aig.Read(data)
	if err != nil {
		return err
	}
	g.OutputsAsBad()
	if len(g.Props) == 0 {
		return errors.New("no property")
	}
	o := b.opts
	o.Stop = func() bool {
		return time.Since(start) > time.Duration(b.seconds)*time.Second
	}
	r, err := mc.Check(g, 0, o)
	if err != nil {
		return err
	}
	took := time.Since(start)
	b.times = append(b.times, took)
	name := strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
	if err := b.save(name, g, r); err != nil {
		return err
	}
	verdict, engine, check := r.Verdict.String(), "", ""
	switch r.Verdict {
	case mc.Reached:
		verdict = fmt.Sprintf("unsafe, %d steps", r.Trace.Steps())
		engine, check = r.Engine.String(), "replayed"
	case mc.Holds:
		verdict, engine = "safe", r.Engine.String()
		if b.check {
			t := time.Now()
			text := r.Proof.Encode(g)
			c, err := proof.Parse(text, g)
			if err == nil {
				err = proof.Check(g, c, 0)
			}
			if err != nil {
				return fmt.Errorf("the certificate fails: %w", err)
			}
			check = fmt.Sprintf("%d clauses, %.2f s", len(c.Clauses),
				time.Since(t).Seconds())
		}
	default:
		verdict = fmt.Sprintf("unknown, safe to %d", r.Safe)
	}
	if r.Verdict != mc.Unknown {
		b.solved++
	}
	fmt.Printf("| %s | %d / %d | %s | %s | %.1fM | %.2f s | %s | %s |\n",
		name, g.NumAnds(), len(g.Latches), verdict, engine,
		float64(r.Steps)/1e6, took.Seconds(), check,
		b.runABC(file, r.Verdict))
	return nil
}

// save writes the files of -out.
func (b *bench) save(name string, g *aig.Graph, r *mc.Result) error {
	if b.out == "" {
		return nil
	}
	files := map[string][]byte{".aag": g.ASCII()}
	if r.Trace != nil {
		files[".wit"] = g.Witness(0, r.Trace)
	}
	if r.Proof != nil {
		files[".proof"] = r.Proof.Encode(g)
	}
	for _, ext := range slices.Sorted(maps.Keys(files)) {
		err := os.WriteFile(filepath.Join(b.out, name+ext), files[ext],
			0o644)
		if err != nil {
			return err
		}
	}
	return nil
}

var frame = regexp.MustCompile(`asserted in frame (\d+)`)

// runABC runs ABC on the file, pdr or, with -depth, bmc3.
func (b *bench) runABC(file string, got mc.Verdict) string {
	if b.abc == "" {
		return ""
	}
	cmd := fmt.Sprintf("pdr -T %d", b.seconds)
	if b.opts.Depth > 0 {
		cmd = fmt.Sprintf("bmc3 -F %d -T %d", b.opts.Depth, b.seconds)
	}
	ctx, cancel := context.WithTimeout(context.Background(),
		time.Duration(b.seconds+10)*time.Second)
	defer cancel()
	start := time.Now()
	out, _ := exec.CommandContext(ctx, b.abc, "-c",
		fmt.Sprintf("read_aiger %s; fold; %s", file, cmd)).CombinedOutput()
	took := time.Since(start).Seconds()
	verdict, want := "unknown", mc.Unknown
	if strings.Contains(string(out), "Property proved") {
		verdict, want = "safe", mc.Holds
	} else if m := frame.FindSubmatch(out); m != nil {
		verdict, want = "unsafe", mc.Reached
	}
	if want != mc.Unknown {
		b.abcOK++
		if got != mc.Unknown && got != want {
			b.wrong++
			verdict += " (DISAGREES)"
		}
	}
	return fmt.Sprintf("%s, %.2f s", verdict, took)
}

func (b *bench) summary(files int) {
	fmt.Printf("\nsolved %d of %d, %d wrong", b.solved, files, b.wrong)
	if b.abc != "" {
		fmt.Printf("; ABC solved %d", b.abcOK)
	}
	if n := len(b.times); n > 0 {
		slices.Sort(b.times)
		fmt.Printf("; time p50 %.2f s, p95 %.2f s, max %.2f s",
			b.times[n/2].Seconds(), b.times[(n*95+99)/100-1].Seconds(),
			b.times[n-1].Seconds())
	}
	fmt.Printf("\nload average after: %s\n", load())
}

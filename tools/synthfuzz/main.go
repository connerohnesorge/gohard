// Command synthfuzz takes random synthesizable VHDL through everything
// that GoHard has for hardware, and through Yosys and GHDL, and compares
// the results (#94):
//
//   - the simulator against the RTL IR, the IR against GoHard's iCE40
//     netlist and against its exports read back (synthtest.Check);
//   - the IR against the netlists that Yosys's synth and synth_ice40 make
//     of the RTLIL export;
//   - the netlist that GHDL's synthesis makes of the same VHDL against
//     the IR.
//
// Every comparison follows the agreement law (docs/semantics.md, Q6).
//
//	go run ./tools/synthfuzz -n 1000                    # seeds 0 to 999
//	go run ./tools/synthfuzz -n 10000 -log campaign.txt # in slices
//	go run ./tools/synthfuzz -tools none -n 1000        # GoHard alone
//
// A run in slices adds one line to the log for each, and the same
// command goes on after the last one, so a stopped campaign loses at
// most a slice. A design that fails is made smaller and written to -out
// (testdata/seeds/synth), where go test replays it.
//
// It is developer-only. yosys, with its ghdl plugin, comes from the nix
// shell .#fpga.
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/synth/synthtest"
)

func main() { os.Exit(run(os.Args[1:], os.Stdout, os.Stderr)) }

type options struct {
	from, n, slice uint64
	jobs, budget   int
	log, out       string
	tools          tools
}

func run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("synthfuzz", flag.ContinueOnError)
	fs.SetOutput(stderr)
	o := options{}
	fs.Uint64Var(&o.from, "from", 0, "first seed")
	fs.Uint64Var(&o.n, "n", 100, "number of designs")
	fs.Uint64Var(&o.slice, "slice", 50, "designs in one slice")
	fs.IntVar(&o.jobs, "j", 2, "designs at the same time")
	fs.IntVar(&o.budget, "minimize", 400,
		"most tries to make a failing design smaller, 0 for none")
	fs.StringVar(&o.log, "log", "", "file with a line for each slice")
	fs.StringVar(&o.out, "out", "testdata/seeds/synth",
		"directory for failing designs")
	names := fs.String("tools", "yosys,ghdl", "tools to use, or none")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 || o.slice == 0 || o.jobs < 1 {
		fmt.Fprintln(stderr, "synthfuzz: bad arguments")
		return 2
	}
	var err error
	if o.tools, err = findTools(*names); err != nil {
		fmt.Fprintln(stderr, "synthfuzz:", err)
		return 2
	}
	sum, err := campaign(o, stdout, stderr)
	if err != nil {
		fmt.Fprintln(stderr, "synthfuzz:", err)
		return 2
	}
	fmt.Fprintln(stdout, "synthfuzz: total", sum)
	if sum.failed > 0 {
		return 1
	}
	return 0
}

// tally is what a slice did.
type tally struct {
	designs, failed         int
	yosys, ice40, ghdl      int // designs compared with each
	crashed                 int // designs GHDL has no netlist for
	equal, defined, unknown int // bits
	lines                   int // of VHDL
	first, last             uint64
}

const tallyFormat = "seeds %d-%d: %d designs, %d lines, %d failed; " +
	"yosys %d, ice40 %d, ghdl %d, ghdl crashed %d; bits %d %d %d"

func (t *tally) fields() []any {
	return []any{&t.first, &t.last, &t.designs, &t.lines, &t.failed,
		&t.yosys, &t.ice40, &t.ghdl, &t.crashed, &t.equal, &t.defined,
		&t.unknown}
}

func (t tally) String() string {
	return fmt.Sprintf(tallyFormat, t.first, t.last, t.designs, t.lines,
		t.failed, t.yosys, t.ice40, t.ghdl, t.crashed, t.equal, t.defined,
		t.unknown)
}

func parseTally(line string) (t tally, err error) {
	_, err = fmt.Sscanf(line, tallyFormat, t.fields()...)
	return t, err
}

func (t *tally) add(u tally) {
	if t.designs == 0 {
		t.first = u.first
	}
	t.last = max(t.last, u.last)
	t.designs += u.designs
	t.failed += u.failed
	t.yosys += u.yosys
	t.ice40 += u.ice40
	t.ghdl += u.ghdl
	t.crashed += u.crashed
	t.equal += u.equal
	t.defined += u.defined
	t.unknown += u.unknown
	t.lines += u.lines
}

// readLog returns the slices a campaign has done.
func readLog(name string) ([]tally, error) {
	f, err := os.Open(name)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []tally
	s := bufio.NewScanner(f)
	for s.Scan() {
		if s.Text() == "" || strings.HasPrefix(s.Text(), "#") {
			continue
		}
		t, err := parseTally(s.Text())
		if err != nil {
			return nil, fmt.Errorf("%s: %q: %w", name, s.Text(), err)
		}
		out = append(out, t)
	}
	return out, s.Err()
}

// campaign runs the slices that the log does not have.
func campaign(o options, stdout, stderr io.Writer) (tally, error) {
	var sum tally
	var done []tally
	if o.log != "" {
		var err error
		if done, err = readLog(o.log); err != nil {
			return sum, err
		}
	}
	end := o.from + o.n
	for first := o.from; first < end; {
		if i := slices.IndexFunc(done, func(t tally) bool {
			return t.first <= first && first <= t.last
		}); i >= 0 {
			sum.add(done[i])
			first = done[i].last + 1
			continue
		}
		last := min(first+o.slice, end) - 1
		for _, t := range done { // not into one that is there
			if t.first > first && t.first <= last {
				last = t.first - 1
			}
		}
		t, err := runSlice(o, first, last, stdout, stderr)
		if err != nil {
			return sum, err
		}
		fmt.Fprintln(stdout, "synthfuzz:", t)
		if o.log != "" {
			if err := appendLine(o.log, t.String()); err != nil {
				return sum, err
			}
		}
		sum.add(t)
		first = last + 1
	}
	return sum, nil
}

func appendLine(name, line string) error {
	f, err := os.OpenFile(name, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

// subject is one design of a slice.
type subject struct {
	seed uint64
	text string
	d    *rtl.Design
	c    synthtest.Counts
	f    *synthtest.MismatchError
	tally
}

// slow is when a design is named that may never be done.
const slow = 2 * time.Minute

func runSlice(o options, first, last uint64, stdout, stderr io.Writer) (
	tally, error,
) {
	xs := make([]*subject, last-first+1)
	each(o.jobs, len(xs), func(i int) {
		x := &subject{seed: first + uint64(i)}
		x.text = synthtest.Design(x.seed)
		late := time.AfterFunc(slow, func() {
			fmt.Fprintf(stderr, "seed %d: not done after %v\n", x.seed,
				slow)
		})
		x.d, x.c, x.f = check(x.text, x.seed)
		late.Stop()
		xs[i] = x
	})
	t := tally{first: first, last: last, designs: len(xs)}
	if err := o.tools.compare(xs, o.jobs); err != nil {
		return t, err
	}
	for _, x := range xs {
		t.lines += strings.Count(x.text, "\n")
		t.equal += x.c.Equal
		t.defined += x.c.Defined
		t.unknown += x.c.Unknown
		t.yosys += x.yosys
		t.ice40 += x.ice40
		t.ghdl += x.ghdl
		t.crashed += x.crashed
		if x.f == nil {
			continue
		}
		t.failed++
		fmt.Fprintf(stdout, "seed %d: %v\n", x.seed, x.f)
		name, err := o.save(x)
		if err != nil {
			return t, err
		}
		fmt.Fprintf(stdout, "seed %d: wrote %s\n", x.seed, name)
	}
	return t, nil
}

// each calls f for 0 to n-1, jobs at a time.
func each(jobs, n int, f func(i int)) {
	var wg sync.WaitGroup
	next := make(chan int)
	for range jobs {
		wg.Go(func() {
			for i := range next {
				f(i)
			}
		})
	}
	for i := range n {
		next <- i
	}
	close(next)
	wg.Wait()
}

// check is synthtest.Check where a panic is a failure too.
func check(text string, seed uint64) (d *rtl.Design, c synthtest.Counts,
	f *synthtest.MismatchError,
) {
	defer func() {
		if r := recover(); r != nil {
			d, f = nil, &synthtest.MismatchError{Stage: "panic",
				Err: fmt.Errorf("%v", r)}
		}
	}()
	return synthtest.Check(text, seed)
}

// save makes the design of x smaller and writes it.
func (o options) save(x *subject) (string, error) {
	why := x.f
	text := synthtest.Minimize(x.text, o.budget, func(s string) bool {
		y := &subject{seed: x.seed, text: s}
		y.d, y.c, y.f = check(s, x.seed)
		if y.f == nil {
			if err := o.tools.compare([]*subject{y}, 1); err != nil {
				return false
			}
		}
		if !x.f.Same(y.f) {
			return false
		}
		why = y.f
		return true
	})
	name := filepath.Join(o.out, fmt.Sprintf("%s-%d.vhd",
		strings.ReplaceAll(x.f.Stage, " ", "-"), x.seed))
	if err := os.MkdirAll(o.out, 0o755); err != nil {
		return "", err
	}
	msg, _, _ := strings.Cut(why.Error(), "\n")
	return name, os.WriteFile(name, fmt.Appendf(nil,
		"-- %s\n-- seed: %d\n%s", msg, x.seed, text), 0o644)
}

package prove_test

import (
	"flag"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

var (
	benches  = flag.Int("prove.benches", 40, "random designs of TestBenches")
	benchDir = flag.String("prove.dump", "",
		"a folder for the files of TestBenches")
)

var (
	noInit = regexp.MustCompile(`(signal (?:q\d|l|o|rr|d0) : std_logic)` +
		`(?: := '.')?;`)
)

// stimulus is how a test bench drives a design.
type stimulus struct {
	seed uint64
	// moment: "apart", no input changes at a clock edge; "after", they
	// do just after it, as what the clock itself drives; "with", rst
	// changes together with the clock.
	moment string
	// held are active for hold steps first, and once says never again.
	held []model.ResetInput
	hold int
	once bool
}

const benchSteps = 400

// bench returns src with a first value for every register and a test
// bench that drives random inputs. An assumption becomes an assertion:
// it shows from when on a run does not count.
func bench(x stimulus, src string) string {
	r := &random{env.SplitMix64{State: x.seed ^ 0xbe}}
	src = noInit.ReplaceAllStringFunc(src, func(s string) string {
		if strings.Contains(s, ":=") {
			return s
		}
		return noInit.FindStringSubmatch(s)[1] + " := '" +
			r.pick("0", "1") + "';"
	})
	src = strings.ReplaceAll(src, " : assume ", " : assert ")
	src = strings.ReplaceAll(src, " : ram_t;",
		" : ram_t := ("+r.pick("0 => \"1\", ", "")+"others => \"0\");")
	const steps = benchSteps
	ins := []string{"clk", "rst", "a"}
	if strings.Contains(src, "clk2 : in") {
		ins = append(ins, "clk2")
	}
	var b strings.Builder
	b.WriteString("library ieee; use ieee.std_logic_1164.all;\n" +
		"entity tb is end;\narchitecture sim of tb is\n")
	// How often an input changes differs from run to run.
	for _, in := range ins {
		rate, v := r.pick("2", "2", "4", "9"), "0"
		word := ""
		for range steps {
			if env.Intn(&r.s, int(rate[0]-'0')) == 0 {
				v = string("10"[v[0]-'0'])
			}
			word += v
		}
		if in == "clk" {
			word = strings.Repeat(r.pick("01", "10"), steps/2)
		}
		for _, q := range x.held {
			if q.Net != in {
				continue
			}
			on, off := "1", "0"
			if q.Low {
				on, off = off, on
			}
			word = strings.Repeat(on, x.hold) + word[x.hold:]
			if x.once {
				word = word[:x.hold] + strings.Repeat(off, steps-x.hold)
			}
		}
		fmt.Fprintf(&b, "  constant w_%s : std_logic_vector(0 to %d) "+
			":=\n", in, steps-1)
		for i := 0; i < steps; i += 50 {
			fmt.Fprintf(&b, "    \"%s\"%s\n", word[i:i+50],
				map[bool]string{true: ";", false: " &"}[i+50 == steps])
		}
		fmt.Fprintf(&b, "  signal %s : std_logic := '%c';\n", in, word[0])
	}
	b.WriteString("begin\n  dut : entity work.top port map (")
	for _, in := range ins {
		fmt.Fprintf(&b, "%s => %s, ", in, in)
	}
	fmt.Fprintf(&b, "y => open);\n  process begin\n"+
		"    for i in 1 to %d loop\n      wait for 5 ns;\n"+
		"      clk <= w_clk(i);\n", steps-1)
	switch x.moment {
	case "apart":
		b.WriteString("      wait for 5 ns;\n      rst <= w_rst(i);\n" +
			"      a <= w_a(i);\n")
	case "after":
		b.WriteString("      wait for 0 ns;\n      rst <= w_rst(i);\n" +
			"      a <= w_a(i);\n      wait for 5 ns;\n")
	case "with":
		b.WriteString("      rst <= w_rst(i);\n      wait for 5 ns;\n" +
			"      a <= w_a(i);\n")
	}
	b.WriteString("    end loop;\n    wait;\n  end process;\n")
	if len(ins) > 3 {
		// Together with the first clock, or at a time of its own.
		at := "5"
		if x.moment == "apart" {
			at = r.pick("5", "5", "7", "12")
		}
		fmt.Fprintf(&b, "  process begin\n    wait for %s ns;\n"+
			"    for i in 1 to %d loop\n      clk2 <= w_clk2(i);\n"+
			"      wait for 10 ns;\n    end loop;\n    wait;\n"+
			"  end process;\n", at, steps-1)
	}
	return src + b.String() + "end;\n"
}

var (
	// resetUse is a reset by rst that no clock edge samples.
	resetUse = regexp.MustCompile(
		`process \(all\) begin if rst = '.' then`)
	directive = regexp.MustCompile(`(?m)^[a-z]\d : (?:assert|cover) .*$`)
	// memory are the words of a property that remembers something.
	memory = regexp.MustCompile(`\b(?:next|until|before|eventually|prev|` +
		`rose|fell|stable|abort|cover)\b|\{`)
)

// together reports whether rst may change in the delta cycle of a clock
// edge. A clocked process that reads it would see the new value and one
// that reads it through a signal the old one, which no design may rely
// on. So rst may only be the first condition of processes, and an
// assertion about it does not count.
func together(src string) bool {
	_, src, _ = strings.Cut(src, "begin\ny <= q0;")
	src = directive.ReplaceAllString(src, "")
	return !strings.Contains(resetUse.ReplaceAllString(src, ""), "rst")
}

// TestBenches: long random simulations never violate what is proved nor
// hit what is unreachable. A simulation counts from its start, so mostly
// the reset is not active first; and if it is, only what remembers
// nothing counts, from the time when it had to be active on.
func TestBenches(t *testing.T) {
	proofs, held, ran, seen := 0, 0, 0, 0
	moments := map[string]int{}
	for seed := uint64(*from); seed < uint64(*from+*benches); seed++ {
		src := oddDesign(seed, true)
		x, why := analyze("top", text(src))
		if why != "" {
			continue
		}
		o := model.Options{Reset: model.ResetFree, KeepInit: seed%4 < 2}
		r0 := &random{env.SplitMix64{State: seed ^ 0x5e7}}
		if !strings.Contains(src, "clk2 : in") && r0.pick("", "", "x") != "" {
			o.Reset = model.ResetOnce
			if r0.pick("first", "once", "once") == "first" {
				o.Reset = model.ResetFirst
			}
		}
		r, err := prove.Run(x.d, prove.Options{Budget: 3_000_000,
			Model: o})
		if err != nil {
			t.Fatal(err)
		}
		// The lines of what holds in every instance.
		fine := map[int]string{}
		no := map[int]bool{}
		for _, p := range r.Props {
			at, ok := prove.Place(x.d, p.Srcs, x.texts)
			if !ok {
				continue
			}
			if p.Status != prove.Proved && p.Status != prove.Unreachable {
				no[at.Line] = true
				continue
			}
			fine[at.Line] = p.Name + " " + p.Status.String()
			proofs++
		}
		for line := range no {
			delete(fine, line)
		}
		assumed := map[int]bool{}
		for i, l := range strings.Split(src, "\n") {
			assumed[i+1] = strings.Contains(l, " : assume ") &&
				strings.HasPrefix(l, "m")
		}
		lines := strings.Split(src, "\n")
		for run := range uint64(2) {
			y := stimulus{seed: seed<<1 | run, moment: "apart",
				once: o.Reset == model.ResetOnce}
			from := trace.Time(0)
			if o.Reset != model.ResetFree && r.Model != nil {
				// Two steps for each edge, and one if the clock is high
				// first.
				y.held = r.Model.Resets
				least := 2*r.Model.ResetSteps + 2
				y.hold = least + env.Intn(&r0.s, 6)
				if y.moment = r0.pick("apart", "after"); len(y.held) > 0 {
					from = trace.Time(least) * 10_000_000
				}
				maps.DeleteFunc(fine, func(at int, _ string) bool {
					return memory.MatchString(lines[at-1])
				})
			} else if y.moment = r0.pick("apart", "after",
				"with"); y.moment == "with" {
				if !together(src) {
					y.moment = "after"
				} else {
					maps.DeleteFunc(fine, func(at int, _ string) bool {
						return strings.Contains(lines[at-1], "rst")
					})
				}
			}
			moments[y.moment]++
			full := bench(y, src)
			if *benchDir != "" {
				dump(t, seed<<1|run, full, fine, assumed, from)
			}
			z, why := parse(text(full))
			if why != "" {
				t.Fatalf("seed %d: %s\n%s", seed, why, full)
			}
			z.cfg.Simulation.StopLevel = "failure" // go on after errors
			out := simrun.Run(simrun.Options{Result: z.res,
				Sim: z.cfg.Simulation, Testbench: "tb",
				Code: simrun.DefaultCode})
			if out.Trace == nil {
				t.Fatalf("seed %d: %v\n%s", seed, out.Diagnostics, full)
			}
			ran++
			// A strong operator that waits when the run ends, maybe early
			// by a value out of range, fails then. It is no violation.
			end := out.Trace.Header.End
			for _, e := range out.Trace.Events {
				seen++
				if assumed[e.Line] && e.Severity >= trace.Error {
					end = min(end, e.Time)
				}
			}
			for _, e := range out.Trace.Events {
				what := fine[e.Line]
				if what == "" || e.Time >= end || e.Time < from ||
					e.Kind !=
						trace.CoverHit && e.Severity < trace.Error {
					continue
				}
				t.Errorf("seed %d run %d, keep %v, %v: %s, but at %d fs: "+
					"%s\n%s", seed, run, o.KeepInit, r.Model.Encoding, what,
					e.Time, e.Message, full)
				break
			}
			held += len(fine)
		}
	}
	t.Logf("%d runs with %d events, %d proofs, %d checks of one in a run; "+
		"inputs change %v", ran, seen, proofs, held, moments)
}

func dump(t testing.TB, id uint64, src string, fine map[int]string,
	assumed map[int]bool, from trace.Time,
) {
	t.Helper()
	var b strings.Builder
	b.WriteString(src)
	fmt.Fprintf(&b, "-- FROM %d\n", from)
	for i := range strings.Split(src, "\n") {
		if fine[i+1] != "" {
			fmt.Fprintf(&b, "-- FINE %d %s\n", i+1, fine[i+1])
		}
		if assumed[i+1] {
			fmt.Fprintf(&b, "-- ASSUMED %d\n", i+1)
		}
	}
	err := os.WriteFile(filepath.Join(*benchDir,
		fmt.Sprintf("d%d.vhd", id)), []byte(b.String()), 0o600)
	if err != nil {
		t.Fatal(err)
	}
}

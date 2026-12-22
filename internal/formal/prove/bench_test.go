package prove_test

import (
	"flag"
	"fmt"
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
	noInit = regexp.MustCompile(`(signal (?:q\d|l|o) : std_logic)` +
		`(?: := '.')?;`)
)

// bench returns src with a first value for every register and a test
// bench that drives random inputs, never at the time of a clock edge.
// An assumption becomes an assertion: it shows from when on a run does
// not count.
func bench(seed uint64, src string) string {
	r := &random{env.SplitMix64{State: seed ^ 0xbe}}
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
	const steps = 400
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
		"    for i in 1 to %d loop\n      wait for 5 ns;\n", steps-1)
	for _, in := range ins {
		if in == "rst" {
			b.WriteString("      wait for 5 ns;\n")
		}
		if in != "clk2" {
			fmt.Fprintf(&b, "      %s <= w_%s(i);\n", in, in)
		}
	}
	b.WriteString("    end loop;\n    wait;\n  end process;\n")
	if len(ins) > 3 {
		// Together with the first clock, or at a time of its own.
		fmt.Fprintf(&b, "  process begin\n    wait for %s ns;\n"+
			"    for i in 1 to %d loop\n      clk2 <= w_clk2(i);\n"+
			"      wait for 10 ns;\n    end loop;\n    wait;\n"+
			"  end process;\n", r.pick("5", "5", "7", "12"), steps-1)
	}
	return src + b.String() + "end;\n"
}

// TestBenches: long random simulations never violate what is proved nor
// hit what is unreachable. The reset is not active first here, as a
// simulation counts from its start.
func TestBenches(t *testing.T) {
	proofs, held, ran, seen := 0, 0, 0, 0
	for seed := range uint64(*benches) {
		src := oddDesign(seed, true)
		x, why := analyze("top", text(src))
		if why != "" {
			continue
		}
		o := model.Options{Reset: model.ResetFree, KeepInit: seed%4 < 2}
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
		for run := range uint64(2) {
			full := bench(seed<<1|run, src)
			if *benchDir != "" {
				dump(t, seed<<1|run, full, fine, assumed)
			}
			y, why := parse(text(full))
			if why != "" {
				t.Fatalf("seed %d: %s\n%s", seed, why, full)
			}
			y.cfg.Simulation.StopLevel = "failure" // go on after errors
			out := simrun.Run(simrun.Options{Result: y.res,
				Sim: y.cfg.Simulation, Testbench: "tb",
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
				if what == "" || e.Time >= end || e.Kind !=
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
	t.Logf("%d runs with %d events, %d proofs, %d checks of one in a run",
		ran, seen, proofs, held)
}

func dump(t testing.TB, id uint64, src string, fine map[int]string,
	assumed map[int]bool,
) {
	var b strings.Builder
	b.WriteString(src)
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

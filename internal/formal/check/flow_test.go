package check_test

import (
	"flag"
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/formal/check"
	"github.com/connerohnesorge/gohard/v2/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/simrun"
	"github.com/connerohnesorge/gohard/v2/internal/synth/synthtest"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// TestFlow asks the simulator about proofs of whole designs: random ones
// with memories, latches, several clocks and buses (synthtest.Stores)
// get random properties, those that a short simulation violates are
// dropped, and what is proved of the rest must be true in longer ones.
// Unlike the other judges it includes the synthesis of all that. The
// properties are sampled at edges of clk: others may see a signal between
// two delta cycles in a simulation, which a proof does not count.

var (
	flowDesigns = flag.Int("check.flow", 12, "random designs of TestFlow")
	flowFrom    = flag.Int("check.flowfrom", 0, "the first of TestFlow")
)

// flow is a design with properties that the simulator and a proof see.
type flow struct {
	text  string // with %s where the properties go
	props []string
	all   int // properties that were tried
}

var outputName = regexp.MustCompile(`(?m)^  o_(\w+) <= `)

func newFlow(seed uint64) *flow {
	// Clocks that are not at their declared level at time 0 have an edge.
	text := regexp.MustCompile(`( ck\d+ : std_logic := )'1'`).
		ReplaceAllString(synthtest.Stores(seed), "$1'0'")
	i := strings.LastIndex(text, "end architecture;")
	f := &flow{text: strings.ReplaceAll(text[:i], "%", "%%") + "%s" +
		text[i:]}
	r := &env.SplitMix64{State: seed}
	n := func(n int) int { return env.Intn(r, n) }
	names := []string{"d0", "d1"}
	for _, m := range outputName.FindAllStringSubmatch(text, -1) {
		names = append(names, m[1], m[1], m[1])
	}
	clocks := []string{"rising_edge(clk)", "rising_edge(clk)",
		"falling_edge(clk)"}
	bit := func() string {
		return fmt.Sprintf("%s(%d) = '%d'", names[n(len(names))], n(4),
			n(2))
	}
	word := func() string {
		return fmt.Sprintf(`%s = "%04b"`, names[2+n(len(names)-2)], n(16))
	}
	some := func() string {
		switch n(5) {
		case 0:
			return word()
		case 1:
			return bit() + " and " + bit()
		case 2:
			return []string{"rst", "en", "a"}[n(3)] + " = '1'"
		}
		return bit()
	}
	for range 90 {
		at := "@" + clocks[n(len(clocks))]
		p := ""
		switch n(8) {
		case 0:
			p = fmt.Sprintf("assert always (not (%s and %s)) %s", word(),
				some(), at)
		case 1:
			p = fmt.Sprintf("assert always (not (%s) or %s) %s", some(),
				bit(), at)
		case 2:
			p = fmt.Sprintf("assert always ((%s) -> next (%s)) %s", some(),
				bit(), at)
		case 3:
			p = fmt.Sprintf("assert never {%s; %s} %s", word(), word(), at)
		case 4:
			p = fmt.Sprintf("assert always {%s; %s} |=> {%s} %s", some(),
				some(), bit(), at)
		case 5:
			p = fmt.Sprintf("assert always ((%s) -> next (stable(%s))) %s",
				some(), names[2+n(len(names)-2)], at)
		case 6:
			p = fmt.Sprintf("cover {%s; %s} %s", word(), word(), at)
		case 7:
			p = fmt.Sprintf("assert always ((%s) -> next (%s = prev(%s))) %s",
				some(), names[2+n(len(names)-2)], names[n(len(names))], at)
		}
		f.props = append(f.props, p)
	}
	f.all = len(f.props)
	return f
}

func (f *flow) source() string {
	var b strings.Builder
	for i, p := range f.props {
		fmt.Fprintf(&b, "  p%d : %s report \"p%d\";\n", i, p, i)
	}
	return fmt.Sprintf(f.text, b.String())
}

// The test bench releases a reset after two cycles of 15 ns, and that is
// when a proof begins. What takes several cycles must not have begun
// before.
const (
	released = 35_000_000
	begun    = released + 45_000_000
)

// seen returns the properties with a violation or hit in a simulation,
// after the reset.
func (f *flow) seen(t *testing.T, d *rtl.Design, seed uint64, n int,
) map[string]bool {
	t.Helper()
	tb, err := synthtest.Testbench(d, nil, 2*seed, n)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.Defaults()
	cfg.Simulation.StopLevel = "failure"
	res := sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: []sema.Source{{Path: "top.vhd", Text: []byte(f.source())},
			{Path: "synth_tb.vhd", Text: []byte(tb)}}})
	run := simrun.Run(simrun.Options{Result: res, Sim: cfg.Simulation,
		Testbench: "synth_tb", Code: simrun.DefaultCode})
	if run.Trace == nil {
		t.Fatalf("%v\n%s", run.Diagnostics, f.source())
	}
	out := map[string]bool{}
	for _, e := range run.Trace.Events {
		if e.Severity < trace.Error && e.Kind != trace.CoverHit {
			continue
		}
		from := trace.Time(begun)
		var i int
		if _, err := fmt.Sscanf(e.Message, "p%d", &i); err == nil &&
			strings.HasPrefix(f.props[i], "assert always (not ") {
			from = released // it is about one cycle
		}
		if e.Time >= from {
			out[e.Message] = true
		}
	}
	return out
}

// check returns the proofs and the counterexamples that a simulation
// contradicts, and counts.
func (f *flow) check(t *testing.T, seed uint64, fault func(*rtl.Design),
	count map[string]int,
) []string {
	t.Helper()
	cfg := config.Defaults()
	cfg.Formal.InitialValues = []string{"free", "declared"}[seed%2]
	o := sourceOptions(t, f.source(), cfg)
	first := f.seen(t, o.D, seed, 60)
	var left []string
	for i, p := range f.props {
		if !first[fmt.Sprintf("p%d", i)] {
			left = append(left, p)
		}
	}
	f.props = left[:min(len(left), 14)]
	o = sourceOptions(t, f.source(), cfg)
	plain := o.D
	if fault != nil {
		o = sourceOptions(t, f.source(), cfg)
		fault(o.D)
	}
	o.Budget, o.Depth = 3_000_000, 20
	r, err := check.Run(o)
	if err != nil {
		t.Fatalf("seed %d: %v\n%s", seed, err, f.source())
	}
	proved := map[string]bool{}
	var wrong []string
	for _, x := range r.Findings {
		if x.Diagnostic != nil &&
			x.Diagnostic.Code == diag.FormalReplayMismatch {
			wrong = append(wrong, x.Message+" (refuted)")
		}
		count[x.Status.String()]++
		if x.Status == prove.Proved || x.Status == prove.Unreachable {
			proved[x.Message] = true
		}
	}
	for s := range uint64(3) {
		if len(proved) == 0 {
			break
		}
		for m := range f.seen(t, plain, seed+1000*(s+1), 300) {
			if proved[m] {
				wrong = append(wrong, m)
				delete(proved, m)
			}
		}
	}
	return wrong
}

func TestFlow(t *testing.T) {
	count := map[string]int{}
	for i := range *flowDesigns {
		seed := uint64(*flowFrom + i)
		f := newFlow(seed)
		for _, m := range f.check(t, seed, nil, count) {
			t.Errorf("seed %d: %s is wrong\n%s", seed, m, f.source())
		}
	}
	t.Log(count)
	if count["proved"] < *flowDesigns {
		t.Error("too few proofs")
	}
}

// TestFlowNotices: the simulator does contradict proofs of hardware that
// is not that of the design.
func TestFlowNotices(t *testing.T) {
	const seeds = 12
	for _, c := range []struct {
		name  string
		fault func(c *rtl.Cell) bool
	}{
		{"or for and", func(c *rtl.Cell) bool {
			ok := c.Kind == rtl.And
			if ok {
				c.Kind = rtl.Or
			}
			return ok
		}},
		{"other clock edge", func(c *rtl.Cell) bool {
			ok := c.Kind == rtl.Dff
			if ok {
				r := *c.Reg
				r.ClockNeg = !r.ClockNeg
				c.Reg = &r
			}
			return ok
		}},
		{"no write", func(c *rtl.Cell) bool {
			ok := c.Kind == rtl.Mem && len(c.Mem.Writes) > 0
			if ok {
				m := *c.Mem
				m.Writes = m.Writes[1:]
				c.Mem = &m
			}
			return ok
		}},
		{"choices swapped", func(c *rtl.Cell) bool {
			ok := c.Kind == rtl.Mux
			if ok {
				c.A, c.B = c.B, c.A
			}
			return ok
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			tried, seen := 0, 0
			for seed := range uint64(seeds) {
				done := false
				wrong := newFlow(seed).check(t, seed,
					func(d *rtl.Design) {
						m := d.Module(d.Top)
						for i := range m.Cells[1:] {
							if (i+int(seed))%2 == 0 {
								done = c.fault(&m.Cells[i+1]) || done
							}
						}
					}, map[string]int{})
				if done {
					tried++
				}
				if len(wrong) > 0 {
					seen++
				}
			}
			t.Logf("%d of %d noticed", seen, tried)
			if seen == 0 {
				t.Error("none is noticed")
			}
		})
	}
}

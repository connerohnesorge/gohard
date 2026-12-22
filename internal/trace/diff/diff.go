// Package diff compares two traces (#76): two seeds, RTL and netlist,
// simulation and hardware, or a run and its replay (#100).
//
// # Modes
//
//   - Exact compares the entries of every delta cycle: values, driving
//     processes, marks and events, and the end times.
//   - Settled compares the value each signal settles on at each time, and
//     the end times. Delta cycles, drivers and events do not count.
//   - Sampled compares the settled values just before each edge of a
//     clock, what a register loads. Edge k of one trace is compared with
//     edge k of the other, whatever their times. In a sampled trace,
//     sample k of the clock's stream is edge k, and only the signals of
//     that stream are compared.
//   - Gold and Gate are Settled, or Sampled if a clock is given, for bits
//     that may be unknown (U, X, W or -): as with -sim-gold and -sim-gate
//     of the Yosys pass sim, an unknown bit of trace A (gold) or of trace
//     B (gate) matches any value. They ignore the strength of a bit too:
//     L is 0 and H is 1.
//
// A value that a capture did not observe is not compared, but in Exact.
//
// # Signals
//
// Signals with the same path are compared, once a map and the name maps
// in the traces have been applied (package tracemap). The names go from
// one trace to the other in whichever direction fits. In Exact, a signal
// that only one trace has is a difference; in any other mode the report
// lists it, and with Options.Strict it is a difference too. Two traces of
// which no value was compared are not the same but an error: they have
// no signal in common, or none that has a value in both. Only in Exact,
// which also compares the processes, events and end times, can two
// traces that declare no signal at all be the same.
//
// Run reads both traces once, chunk by chunk, and holds one value per
// signal and the entries of one time step.
package diff

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

// Mode is what counts as a difference.
type Mode uint8

// Modes.
const (
	Exact Mode = iota
	Settled
	Sampled
	Gold
	Gate
)

var modeNames = [...]string{Exact: "exact", Settled: "settled",
	Sampled: "sampled", Gold: "gold", Gate: "gate"}

func (m Mode) String() string {
	if int(m) < len(modeNames) {
		return modeNames[m]
	}
	return fmt.Sprintf("mode(%d)", uint8(m))
}

// ModeNames are the names of the modes.
func ModeNames() []string { return modeNames[:] }

// ParseMode returns the mode with the name s.
func ParseMode(s string) (Mode, bool) {
	i := slices.Index(modeNames[:], s)
	return Mode(max(i, 0)), i >= 0
}

// Options configure Run.
type Options struct {
	Mode Mode
	// Clock is the path of the clock in either trace, or the name of a
	// stream of a sampled one. Sampled needs it, Gold and Gate may have
	// it.
	Clock   string
	Falling bool // sample at falling edges
	Map     *tracemap.Map
	// Strict makes every signal, or part of one, that only one trace has
	// a difference (Only).
	Strict bool
	// Max is the number of divergences to report: 0 is the first one,
	// a negative number all of them. Run stops when it has them.
	Max int
}

// Kind is what differs.
type Kind uint8

// Kinds of divergence.
const (
	// Value: the values of a signal differ, or in Exact only one trace
	// has a change.
	Value Kind = iota
	// Driver: in Exact, the values agree, but their processes or marks
	// do not.
	Driver
	// Event: an assert, report or cover event differs (Exact).
	Event
	// End: one trace ends before the other.
	End
	// Width: a signal has another number of elements in the other trace,
	// so none of its values agree (every mode but Exact, where each
	// change is a difference).
	Width
	// Only: one trace has no such signal, or not all of it (Strict).
	Only
)

var kindNames = [...]string{Value: "value", Driver: "driver",
	Event: "event", End: "end", Width: "width", Only: "only"}

func (k Kind) String() string { return kindNames[k] }

// Side is one trace at a divergence.
type Side struct {
	// Signal is the path; "" if the trace has no such signal.
	Signal string
	// Value is the text of the value or event, the elements a slice
	// covers only; "" if there is none.
	Value string
	// Time and Delta are of the entry Value is from, and Process and Src
	// its process and that one's source.
	Time         trace.Time
	Delta        uint32
	Process, Src string
	// Modeled is the mark of the change: a stand-in or a replay drives
	// the value.
	Modeled bool
}

// Divergence is one difference.
type Divergence struct {
	Kind Kind
	// Time and Delta are where the traces differ. Delta is 0 unless the
	// mode is Exact. For a sampled comparison Time is that of the edge
	// in A and Sample its number.
	Time   trace.Time
	Delta  uint32
	Sample uint64
	A, B   Side
	// Approx says that a name map relates the signals only as a best
	// effort: the difference may be one of the map.
	Approx bool
}

// Skip is a pair of signals that is not compared, and why.
type Skip struct{ A, B, Reason string }

// Report is the outcome of Run.
type Report struct {
	Mode Mode
	// Divergences are in time order, the pairs of one time by path.
	Divergences []Divergence
	// Truncated says that Run stopped at Options.Max.
	Truncated bool
	// Signals is the number of compared pairs.
	Signals int
	// OnlyA and OnlyB are the signals with no partner.
	OnlyA, OnlyB []string
	Skipped      []Skip
	// SamplesA and SamplesB count the edges of the clock that Run read.
	SamplesA, SamplesB uint64
	EndA, EndB         trace.Time
}

// Same reports whether nothing differs.
func (r *Report) Same() bool { return len(r.Divergences) == 0 }

// errStop ends a comparison that has its Max divergences.
var errStop = errors.New("stop")

type differ struct {
	o    Options
	a, b *side
	rep  *Report

	pairs []pair
	// The pairs of each signal.
	ofA, ofB [][]int
	touched  []int
	mark     []bool
	// openA and openB are the elements of each signal that no slice of a
	// name map covers, for a signal that has pairs.
	openA, openB [][]int
	// wide are the signals with the same name that differ in width.
	wide [][2]int
	// compared says that some value was compared.
	compared bool
}

// pair is two signals to compare. conv takes the value of b to a's type,
// or if rev, that of a to b's.
type pair struct {
	a, b int
	conv *tracemap.Conv
	rev  bool
	// approx is NameMap.Approx.
	approx bool
	// bad says that the last comparison found va and vb different.
	bad    bool
	va, vb trace.Value
}

// Run compares a and b.
func Run(a, b *trace.Reader, o Options) (*Report, error) {
	d := &differ{o: o, a: newSide(a), b: newSide(b),
		rep: &Report{Mode: o.Mode, EndA: a.Header().End,
			EndB: b.Header().End}}
	defer d.a.stop()
	defer d.b.stop()
	switch {
	case int(o.Mode) >= len(modeNames):
		return nil, fmt.Errorf("unknown mode %d", o.Mode)
	case o.Mode == Sampled && o.Clock == "":
		return nil, errors.New("a sampled comparison needs a clock")
	case o.Clock != "" && (o.Mode == Exact || o.Mode == Settled):
		return nil, fmt.Errorf("the mode %s takes no clock", o.Mode)
	}
	if err := d.match(); err != nil {
		return nil, err
	}
	err := d.only()
	switch {
	case err != nil:
	case o.Mode == Exact:
		err = d.exact()
	case o.Clock != "":
		err = d.sampled()
	default:
		if err = d.widths(nil, nil); err == nil {
			err = d.settled()
		}
	}
	if err != nil && !errors.Is(err, errStop) {
		return nil, err
	}
	// Exact compares more than values: two traces without any signal
	// have the same processes, events and end.
	bare := o.Mode == Exact && len(d.ofA)+len(d.ofB) == 0
	if d.rep.Same() && !d.compared && !bare {
		return nil, errors.New("no signal has a value in both, so nothing " +
			"was compared")
	}
	return d.rep, nil
}

// only reports the signals without a partner as differences.
func (d *differ) only() error {
	if !d.o.Strict {
		return nil
	}
	for _, p := range d.rep.OnlyA {
		if err := d.report(Divergence{Kind: Only,
			A: Side{Signal: p}}); err != nil {
			return err
		}
	}
	for _, p := range d.rep.OnlyB {
		if err := d.report(Divergence{Kind: Only,
			B: Side{Signal: p}}); err != nil {
			return err
		}
	}
	return nil
}

// Traces is Run of traces in memory.
func Traces(a, b *trace.Trace, o Options) (*Report, error) {
	ra, err := trace.TraceReader(a)
	if err != nil {
		return nil, err
	}
	rb, err := trace.TraceReader(b)
	if err != nil {
		return nil, err
	}
	return Run(ra, rb, o)
}

func (d *differ) report(x Divergence) error {
	n := d.o.Max
	if n == 0 {
		n = 1
	}
	d.rep.Divergences = append(d.rep.Divergences, x)
	if n > 0 && len(d.rep.Divergences) >= n {
		d.rep.Truncated = true
		return errStop
	}
	return nil
}

// ends reports traces of different lengths.
func (d *differ) ends() error {
	a, b := d.rep.EndA, d.rep.EndB
	if a == b {
		return nil
	}
	return d.report(Divergence{Kind: End, Time: min(a, b),
		A: Side{Time: a}, B: Side{Time: b}})
}

// widths reports the signals that differ in width: of the streams of the
// samplers x and y, if they are given.
func (d *differ) widths(x, y *sampler) error {
	for _, w := range d.wide {
		a, b := &d.a.t.Signals[w[0]], &d.b.t.Signals[w[1]]
		if x != nil && x.sig < 0 && a.Stream != x.stream ||
			y != nil && y.sig < 0 && b.Stream != y.stream {
			continue
		}
		text := func(t *trace.Trace, s *trace.Signal, i int) Side {
			n := 1
			if t.SignalType(i).Kind == trace.Array {
				n = s.Len()
			}
			return Side{Signal: s.Path,
				Value: fmt.Sprintf("%d elements", n)}
		}
		if err := d.report(Divergence{Kind: Width,
			A: text(d.a.t, a, w[0]),
			B: text(d.b.t, b, w[1])}); err != nil {
			return err
		}
	}
	return nil
}

// touch marks the pairs of a signal of a (or b) for comparison.
func (d *differ) touch(pairs []int) {
	for _, p := range pairs {
		if !d.mark[p] {
			d.mark[p] = true
			d.touched = append(d.touched, p)
		}
	}
}

// compare compares the touched pairs and reports each that differs in
// another way than when it was last compared.
func (d *differ) compare(at trace.Time, sample uint64) error {
	slices.Sort(d.touched)
	ps := d.touched
	d.touched = d.touched[:0]
	for _, i := range ps {
		d.mark[i] = false
	}
	for _, i := range ps {
		p := &d.pairs[i]
		ca, cb := &d.a.cur[p.a], &d.b.cur[p.b]
		if !ca.set || !cb.set || !ca.Value.Observed() ||
			!cb.Value.Observed() {
			p.bad = false
			continue
		}
		d.compared = true
		if d.equal(p, ca.Value, cb.Value) {
			p.bad = false
			continue
		}
		va, vb := p.parts(ca.Value, cb.Value)
		if p.bad && va.Equal(p.va) && vb.Equal(p.vb) {
			continue
		}
		p.bad, p.va, p.vb = true, va, vb
		err := d.report(Divergence{Kind: Value, Time: at, Sample: sample,
			Approx: p.approx,
			A:      d.a.side(p.a, &ca.Change, va),
			B:      d.b.side(p.b, &cb.Change, vb)})
		if err != nil {
			return err
		}
	}
	return nil
}

// parts returns the elements of both values that p compares.
func (p *pair) parts(va, vb trace.Value) (trace.Value, trace.Value) {
	if p.rev {
		return va, p.conv.Part(vb)
	}
	return p.conv.Part(va), vb
}

// equal reports whether the values of p match in the mode.
func (d *differ) equal(p *pair, va, vb trace.Value) bool {
	va, vb = p.parts(va, vb)
	// from is converted, and compared with to.
	from, to := vb, va
	fromX, toX := d.o.Mode == Gate, d.o.Mode == Gold
	if p.rev {
		from, to = to, from
		fromX, toX = toX, fromX
	}
	v, ok := p.conv.Value(from)
	if !ok {
		return fromX && p.conv.Matches(from, to)
	}
	m := p.conv.TargetBits()
	if d.o.Mode < Gold || m == "" || !v.Observed() {
		return v.Equal(to)
	}
	x, y := tracemap.Bits(m, v), tracemap.Bits(m, to)
	if len(x) != len(y) {
		return false
	}
	for i := range x {
		if tracemap.Strong(x[i]) != tracemap.Strong(y[i]) &&
			(!fromX || !tracemap.IsUnknown(x[i])) &&
			(!toX || !tracemap.IsUnknown(y[i])) {
			return false
		}
	}
	return true
}

// settled compares the settled values of every time step.
func (d *differ) settled() error {
	last := min(d.rep.EndA, d.rep.EndB)
	for {
		at, _, ok, err := d.next()
		if err != nil {
			return err
		}
		if !ok || at > last {
			return d.ends()
		}
		for _, s := range []struct {
			s  *side
			of [][]int
		}{{d.a, d.ofA}, {d.b, d.ofB}} {
			err := s.s.step(at, func(c *trace.Change) {
				s.s.apply(c)
				d.touch(s.of[c.Signal])
			})
			if err != nil {
				return err
			}
		}
		if err := d.compare(at, 0); err != nil {
			return err
		}
	}
}

// next is the first cycle that a or b has an entry in.
func (d *differ) next() (trace.Time, uint32, bool, error) {
	x, okA := d.a.peek()
	y, okB := d.b.peek()
	if err := cmp.Or(d.a.err, d.b.err); err != nil {
		return 0, 0, false, err
	}
	if !okA && !okB {
		return 0, 0, false, nil
	}
	if !okA {
		x = y
	}
	at, delta := x.Pos()
	if okB {
		t, n := y.Pos()
		if t < at || t == at && n < delta {
			at, delta = t, n
		}
	}
	return at, delta, true, nil
}

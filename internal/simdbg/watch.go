package simdbg

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// watch.go is what stops a run besides a statement: signal-event data
// breakpoints, conditions on signals, and reports and diagnostics.
// Every hit is found in the history of the run, so a watch never
// reaches the kernel, cannot change the run, and works the same
// backwards and in a finished trace.

// Watch is a data breakpoint: it hits at the end of a delta cycle.
type Watch struct {
	// ID is the client's name for it; Result.Watches holds the IDs of
	// the watches that hit.
	ID int
	// text describes it in messages.
	text string
	sig  int // -1: cond alone
	elem int // -1: the whole signal
	cond *cond
	// of is the history it reads; the rest is what it was made of.
	of                *history
	signal, condition string
	scopes            []string
}

// String describes the watch: its signal and condition.
func (w *Watch) String() string { return w.text }

// Alarms are the reports and diagnostics that stop a run.
type Alarms struct {
	// Severity stops at an assertion violation or report of this
	// severity or above (NoSeverity: at none).
	Severity trace.Severity
	// Glitch stops at every sim/glitch diagnostic: at the end of the
	// time step the signal glitched in.
	Glitch bool
	// Race stops where the traces of two seeds first differ
	// (sim/race).
	Race bool
}

// point is a position in a run: after cyc cycles (n is boundary), or
// at statement n, which starts in cycle cyc.
type point struct{ cyc, n int64 }

// boundary is the n of the end of a cycle: after its statements.
const boundary = int64(1)<<62 - 1

func (p point) compare(q point) int {
	return cmp.Or(cmp.Compare(p.cyc, q.cyc), cmp.Compare(p.n, q.n))
}

// SignalRef is a signal a watch or a query names.
type SignalRef struct {
	// Path is the signal's path, with the index of one element.
	Path string
	// sig is its index in the history, elem the element or -1.
	sig, elem int
}

// find returns the signal called name: its whole path, its path below
// one of the scopes (innermost first), or the end of its path when no
// other signal ends so. An index picks one element of an array:
// "dut.q(3)". Names are matched in lower case, as paths are written.
func (h *history) find(name string, scopes []string) (SignalRef, error) {
	base, index := strings.TrimSpace(name), ""
	if i := strings.IndexByte(base, '('); i > 0 &&
		strings.HasSuffix(base, ")") {
		base, index = base[:i], base[i+1:len(base)-1]
	}
	if !strings.Contains(base, `\`) {
		base = strings.ToLower(base)
	}
	sig, ok := h.byPath[base]
	for i := 0; i < len(scopes) && !ok; i++ {
		sig, ok = h.byPath[scopes[i]+"."+base]
	}
	if !ok && base != "" {
		var found []int
		for i := range h.design.Signals {
			if strings.HasSuffix(h.design.Signals[i].Path, "."+base) {
				found = append(found, i)
			}
		}
		if len(found) > 1 {
			var ps []string
			for _, i := range found[:min(4, len(found))] {
				ps = append(ps, h.design.Signals[i].Path)
			}
			return SignalRef{}, fmt.Errorf("%s names %d signals: %s",
				base, len(found), strings.Join(ps, ", "))
		}
		if len(found) == 1 {
			sig, ok = found[0], true
		}
	}
	if !ok {
		return SignalRef{}, fmt.Errorf("no signal %s", name)
	}
	s := &h.design.Signals[sig]
	r := SignalRef{Path: s.Path, sig: sig, elem: -1}
	if index == "" {
		return r, nil
	}
	n, err := strconv.ParseInt(strings.TrimSpace(index), 10, 64)
	if ty, _ := h.typeOf(sig); err != nil || ty == nil ||
		ty.Kind != trace.Array {
		return SignalRef{}, fmt.Errorf("%s has no element (%s)", s.Path,
			index)
	}
	e := n - s.Left
	if s.Downto {
		e = s.Left - n
	}
	if e < 0 || e >= int64(s.Len()) {
		return SignalRef{}, fmt.Errorf("%s has no element (%d)", s.Path,
			n)
	}
	r.elem = int(e)
	r.Path += "(" + strconv.FormatInt(n, 10) + ")"
	return r, nil
}

// newWatch builds a watch. With a signal and no condition it hits on
// every event of the signal (of the element); with both, on an event
// that leaves the condition true at the end of its delta cycle; with a
// condition alone, when the condition becomes true.
func (h *history) newWatch(id int, signal, condition string,
	scopes []string,
) (*Watch, error) {
	names := func(n string) (int, int, error) {
		r, err := h.find(n, scopes)
		return r.sig, r.elem, err
	}
	w := &Watch{ID: id, sig: -1, elem: -1, of: h, signal: signal,
		condition: condition, scopes: scopes}
	var self *operand
	if signal != "" {
		r, err := h.find(signal, scopes)
		if err != nil {
			return nil, err
		}
		w.sig, w.elem, w.text = r.sig, r.elem, r.Path
		o := signalOperand(h, r.sig, r.elem)
		self = &o
	}
	if c := strings.TrimSpace(condition); c != "" {
		p, err := parseCond(h, c, self, names)
		if err != nil {
			return nil, err
		}
		w.cond = p
		switch {
		case w.text == "":
			w.text = c
		case isRelop(c[:1]) || strings.HasPrefix(c, "/="):
			w.text += " " + c
		default:
			w.text += " when " + c
		}
	}
	if signal == "" && w.cond == nil {
		return nil, errors.New("want a signal or a condition")
	}
	return w, nil
}

// hits reports whether w hits at the end of cycle c.
func (w *Watch) hits(h *history, c int64) bool {
	if w.sig >= 0 {
		return changed(h, w.sig, w.elem, c) &&
			(w.cond == nil || w.cond.root(h, c))
	}
	if c <= 1 || !w.cond.ev && !slices.ContainsFunc(w.cond.sigs,
		func(s int) bool { return h.event(s, c) != nil }) {
		return false // the condition is what it was a cycle before
	}
	return w.cond.root(h, c) && (w.cond.ev || !w.cond.root(h, c-1))
}

// hit is where the run stops besides a statement or a step.
type hit struct {
	at     point
	reason string
	text   string
	ids    []int
	proc   int // the process to show, -1 none
}

// plain is a stop no process caused.
func plain(reason string) hit { return hit{reason: reason, proc: -1} }

// watcher finds the hits of a session's watches and alarms.
type watcher struct {
	watches []*Watch
	alarms  Alarms
	// races are the points of Alarms.Race, once computed.
	races []hit
}

func (w *watcher) idle() bool {
	return len(w.watches) == 0 && w.alarms == Alarms{}
}

// in returns the hits in cycle c in order; the hits at one point are
// one hit.
func (w *watcher) in(h *history, c int64) []hit {
	if c < 1 || c > h.length() || w.idle() {
		return nil
	}
	var out []hit
	add := func(x hit) {
		for i := range out {
			if out[i].at == x.at {
				out[i].text += "; " + x.text
				out[i].ids = append(out[i].ids, x.ids...)
				return
			}
		}
		out = append(out, x)
	}
	for _, x := range w.watches {
		if !x.hits(h, c) {
			continue
		}
		t := hit{at: point{c, boundary}, reason: ReasonData,
			text: x.text, ids: []int{x.ID}, proc: -1}
		for _, s := range append([]int{x.sig}, x.condSigs()...) {
			if s < 0 {
				continue
			}
			if e := h.event(s, c); e != nil {
				t.proc = int(e.proc)
				break
			}
		}
		add(t)
	}
	if s := w.alarms.Severity; s != trace.NoSeverity {
		for _, e := range h.events[h.recs[c-1].event:h.recs[c].event] {
			if e.Severity < s || e.Kind != trace.Assert &&
				e.Kind != trace.Report {
				continue
			}
			x := hit{at: point{c, boundary}, reason: ReasonException,
				text: e.Severity.String() + ": " + e.Message,
				proc: e.Process}
			if e.stmt > 0 {
				x.at.n = e.stmt
			}
			add(x)
		}
	}
	if w.alarms.Glitch {
		i, _ := slices.BinarySearchFunc(h.glitch, c,
			func(g glitch, c int64) int { return cmp.Compare(g.cyc, c) })
		for ; i < len(h.glitch) && h.glitch[i].cyc == c; i++ {
			add(hit{at: point{c, boundary}, reason: ReasonException,
				text: h.glitch[i].text, proc: -1})
		}
	}
	if w.alarms.Race {
		for _, r := range w.races {
			if r.at.cyc == c {
				add(r)
			}
		}
	}
	slices.SortStableFunc(out, func(a, b hit) int {
		return a.at.compare(b.at)
	})
	return out
}

func (w *Watch) condSigs() []int {
	if w.cond == nil {
		return nil
	}
	return w.cond.sigs
}

// after returns the first hit of cycle c after p.
func (w *watcher) after(h *history, c int64, p point) (hit, bool) {
	for _, x := range w.in(h, c) {
		if x.at.compare(p) > 0 {
			return x, true
		}
	}
	return hit{}, false
}

// before returns the last hit of cycle c before p.
func (w *watcher) before(h *history, c int64, p point) (hit, bool) {
	xs := w.in(h, c)
	for i := len(xs) - 1; i >= 0; i-- {
		if xs[i].at.compare(p) < 0 {
			return xs[i], true
		}
	}
	return hit{}, false
}

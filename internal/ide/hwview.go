package ide

import (
	"cmp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/cst"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/infer"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// The views of the hardware (#97): hovers and lenses. Both show what
// was synthesized last, for the current text: a unit is looked up by
// name, and a hover needs its text to be the same.

// A place is a module with the design it is in.
type place struct {
	d *rtl.Design
	m *rtl.Module
}

// modules returns the modules of the architecture u, or of all
// architectures of the entity u.
func (h *Hardware) modules(u *sema.Unit) []place {
	ent := string(u.Name)
	if u.Kind == sema.UnitArchitecture {
		ent = string(u.Of)
	}
	var out []place
	for _, t := range h.Tops {
		if t.Design == nil {
			continue
		}
		for _, m := range t.Design.Modules {
			if m.Kind == rtl.Logic && m.Library == string(u.Library) &&
				m.Entity == ent && (u.Kind != sema.UnitArchitecture ||
				m.Arch == string(u.Name)) {
				out = append(out, place{t.Design, m})
			}
		}
	}
	return out
}

func unitText(u *sema.Unit) string {
	s := u.Node.Span()
	return string(u.File.Text[s.Start:s.End])
}

// then returns the unit that the unit u of another analysis was when h
// was made.
func (h *Hardware) then(u *sema.Unit) *sema.Unit {
	if h.Result == nil {
		return nil
	}
	for _, x := range h.Result.Units {
		if x.Kind == u.Kind && x.Library == u.Library &&
			x.Name == u.Name && x.Of == u.Of && !x.Duplicate {
			return x
		}
	}
	return nil
}

// both runs f on the analysis of snap and the hardware of hw.
func both[T any](a *Analyzer, snap, hw *server.Snapshot,
	f func(*Analysis, *Hardware) T,
) server.Task[T] {
	return server.Chain(a.Analysis(snap),
		func(an *Analysis) server.Task[T] {
			return server.Chain(a.last(hw),
				func(h *Hardware) server.Task[T] {
					return server.Done(f(an, h))
				})
		})
}

// HardwareHover implements server.Synthesizer.
func (a *Analyzer) HardwareHover(q server.Query, hw *server.Snapshot,
) server.Task[[]string] {
	return server.Chain(a.Analysis(q.Snap),
		func(an *Analysis) server.Task[[]string] {
			if d, _ := an.object(q); d == nil {
				return server.Done[[]string](nil)
			}
			return server.Chain(a.last(hw),
				func(h *Hardware) server.Task[[]string] {
					return server.Done(h.hover(an, q))
				})
		})
}

// maxObjects is the most objects that a hover describes one by one.
const maxObjects = 4

func (h *Hardware) hover(an *Analysis, q server.Query) []string {
	d, field := an.object(q)
	if d == nil || len(h.Tops) == 0 {
		return nil
	}
	u := unitAt(d.File, d.Span.Start)
	if u == nil {
		return nil
	}
	old := h.then(u)
	if old == nil || unitText(old) != unitText(u) {
		return nil
	}
	at := d.Span.Start - u.Node.Span().Start + old.Node.Span().Start
	var names, texts []string
	for _, p := range h.modules(old) {
		z := infer.NewDescriber(p.d, p.m)
		z.Text = h.source(p.d)
		for _, n := range p.objects(old.File.Path, at) {
			ls := z.Object(n + field)
			if len(ls) == 0 {
				continue
			}
			t := strings.Join(ls, "; ")
			if !slices.Contains(texts, t) {
				names = append(names, n+field)
				texts = append(texts, t)
			}
		}
	}
	if len(texts) == 0 {
		return nil
	}
	head := "**Hardware**"
	if h.key != an.key {
		head += " (when last saved)"
	}
	if len(texts) == 1 {
		return []string{head + ": " + texts[0]}
	}
	// Generate iterations and generics make different hardware of it.
	out := []string{head + ":"}
	for i, t := range texts {
		if i == maxObjects {
			out = append(out, "and "+strconv.Itoa(len(texts)-i)+
				" other forms")
			break
		}
		out = append(out, "`"+names[i]+"`: "+t)
	}
	return out
}

// object returns the signal, variable or port that q names, and the
// record element of it that q names as a path (".state").
func (an *Analysis) object(q server.Query) (*sema.Decl, string) {
	t, ok := an.At(q)
	if !ok || t.Decl == nil {
		return nil, ""
	}
	d, field := t.Decl, ""
	if d.Kind == sema.DeclElement && t.IsRef {
		f := t.Ref.File
		var name cst.Node
		n := f.Root().Covering(t.Span.Start, t.Span.End)
		for ; !n.IsZero() && n.Span().End == t.Span.End; n = n.Parent() {
			if n.Kind() == cst.KindSelectedName {
				name = n
			}
		}
		if name.IsZero() {
			return nil, ""
		}
		ref, ok := an.Result.RefAt(f.Path, name.Span().Start)
		if !ok || ref.Decl == nil {
			return nil, ""
		}
		d = ref.Decl
		field = string(f.Text[ref.Span.End:t.Span.End])
	}
	switch d.Kind {
	case sema.DeclSignal, sema.DeclVariable, sema.DeclPort,
		sema.DeclSharedVariable:
	default:
		return nil, ""
	}
	if d.File == nil || d.File.Bundled {
		return nil, ""
	}
	return d, field
}

// objects returns the names of the objects declared at the offset at.
func (p place) objects(path string, at int) []string {
	var out []string
	add := func(name string, m rtl.Meta) {
		if name != "" && !strings.Contains(name, "$") &&
			len(m.Srcs) > 0 && m.Srcs[0].Start == at &&
			p.d.FilePath(m.Srcs[0].File) == path {
			out = append(out, name)
		}
	}
	for i := 1; i < len(p.m.Nets); i++ {
		add(p.m.Nets[i].Name, p.m.Nets[i].Meta)
	}
	for i := 1; i < len(p.m.Cells); i++ {
		if c := &p.m.Cells[i]; c.Kind == rtl.Mem {
			add(c.Name, c.Meta)
		}
	}
	return out
}

// source returns the text of a span of d.
func (h *Hardware) source(d *rtl.Design) func(rtl.Span) string {
	return func(s rtl.Span) string {
		t := h.text(d.FilePath(s.File))
		if s.Start < 0 || s.End > len(t) || s.Start > s.End {
			return ""
		}
		return string(t[s.Start:s.End])
	}
}

// amounts count hardware. An array, to take the least and the most of
// each over the forms that a unit has.
type amounts [8]int

const (
	aRegisters = iota
	aRegBits
	aLatches
	aLatchBits
	aMemories
	aMemBits
	aMultipliers
	aMachines
)

func (a *amounts) add(b amounts) {
	for i := range a {
		a[i] += b[i]
	}
}

// cells counts the hardware of the cells of m that in accepts.
func cells(m *rtl.Module, in func(*rtl.Cell) bool) amounts {
	var a amounts
	for i := 1; i < len(m.Cells); i++ {
		c := &m.Cells[i]
		if !in(c) {
			continue
		}
		switch c.Kind {
		case rtl.Dff:
			a[aRegisters]++
			a[aRegBits] += m.Net(c.Y).Width
		case rtl.Latch:
			a[aLatches]++
			a[aLatchBits] += m.Net(c.Y).Width
		case rtl.Mem:
			a[aMemories]++
			a[aMemBits] += c.Mem.Depth * c.Mem.Width
		case rtl.Mul, rtl.Macc:
			a[aMultipliers]++
		}
	}
	return a
}

// below counts the hardware of a module and its instances.
func below(d *rtl.Design, m *rtl.Module, seen map[*rtl.Module]amounts,
) amounts {
	if a, ok := seen[m]; ok {
		return a
	}
	a := cells(m, func(*rtl.Cell) bool { return true })
	for i := range m.Notes {
		if m.Notes[i].Kind == infer.NoteFSM {
			a[aMachines]++
		}
	}
	for i := 1; i < len(m.Cells); i++ {
		if c := &m.Cells[i]; c.Kind == rtl.Inst {
			if sub := d.Module(c.Inst.Of); sub != nil {
				a.add(below(d, sub, seen))
			}
		}
	}
	seen[m] = a
	return a
}

// A span of amounts over the forms of a unit.
type spread struct{ lo, hi amounts }

func spreadOf(as []amounts) spread {
	s := spread{as[0], as[0]}
	for _, a := range as {
		for i := range a {
			s.lo[i] = min(s.lo[i], a[i])
			s.hi[i] = max(s.hi[i], a[i])
		}
	}
	return s
}

func (s spread) num(i int) string {
	if s.lo[i] == s.hi[i] {
		return strconv.Itoa(s.hi[i])
	}
	return strconv.Itoa(s.lo[i]) + "–" + strconv.Itoa(s.hi[i])
}

func (s spread) count(i int, one, many string) string {
	if s.lo[i] == 1 && s.hi[i] == 1 {
		return "1 " + one
	}
	return s.num(i) + " " + many
}

// parts words what there is. The lens is made of parts so that the
// mapper's estimates (#99) join it, and implementation results (#87)
// can: one lens for all of them.
func (s spread) parts() []string {
	var out []string
	if s.hi[aRegisters] > 0 {
		out = append(out, s.count(aRegisters, "register", "registers")+
			" ("+s.count(aRegBits, "bit", "bits")+")")
	}
	if s.hi[aLatches] > 0 {
		out = append(out, s.count(aLatches, "latch", "latches")+
			" ("+s.count(aLatchBits, "bit", "bits")+")")
	}
	if s.hi[aMemories] > 0 {
		out = append(out, s.count(aMemories, "memory", "memories")+
			" ("+s.count(aMemBits, "bit", "bits")+")")
	}
	if s.hi[aMultipliers] > 0 {
		out = append(out, s.count(aMultipliers, "multiplier",
			"multipliers"))
	}
	if s.hi[aMachines] > 0 {
		out = append(out, s.count(aMachines, "state machine",
			"state machines"))
	}
	return out
}

// HardwareLenses implements server.Synthesizer.
func (a *Analyzer) HardwareLenses(snap, hw *server.Snapshot, uri string,
) server.Task[[]server.Lens] {
	return both(a, snap, hw, func(an *Analysis, h *Hardware,
	) []server.Lens {
		a.mu.Lock()
		es := a.estimates
		a.mu.Unlock()
		return h.lenses(an, uri, es)
	})
}

// lenses are a summary above each architecture, its instances included,
// and one above each process that holds state.
func (h *Hardware) lenses(an *Analysis, uri string, es []estimate,
) []server.Lens {
	path, ok := an.Path(uri)
	if !ok || an.Result == nil {
		return nil
	}
	f, ok := an.Result.File(path)
	if !ok {
		return nil
	}
	var out []server.Lens
	seen := map[*rtl.Module]amounts{}
	stale := ""
	if h.key != an.key {
		stale = " (when last saved)"
	}
	for _, u := range f.Units {
		if u.Kind != sema.UnitArchitecture || u.Duplicate ||
			u.Decl == nil {
			continue
		}
		old := h.then(u)
		if old == nil {
			continue
		}
		ms := h.modules(old)
		if len(ms) == 0 {
			continue
		}
		lens := func(at cst.Range, as []amounts, none, more string) {
			ps := spreadOf(as).parts()
			if len(ps) == 0 && none != "" {
				ps = []string{none}
			}
			if more != "" {
				ps = append(ps, more)
			}
			if len(ps) > 0 {
				out = append(out, server.Lens{Span: Span(at),
					Title: strings.Join(ps, " · ") + stale})
			}
		}
		var as []amounts
		for _, p := range ms {
			as = append(as, below(p.d, p.m, seen))
		}
		lens(u.Decl.Span, as, "no registers or memories",
			estimated(es, ms))
		now, before := processes(u), processes(old)
		if len(now) != len(before) {
			continue // the processes of an edited unit pair up in order
		}
		for i, n := range before {
			as = as[:0]
			for _, p := range ms {
				as = append(as, cells(p.m, p.within(old.File.Path, n)))
			}
			lens(now[i], as, "", "")
		}
	}
	slices.SortStableFunc(out, func(a, b server.Lens) int {
		return cmp.Compare(a.Span.Start, b.Span.Start)
	})
	return out
}

func processes(u *sema.Unit) []cst.Range {
	var out []cst.Range
	for n := range u.Node.Descendants() {
		if n.Kind() == cst.KindProcessStmt && !n.Inactive() {
			out = append(out, n.Span())
		}
	}
	return out
}

// within accepts the cells that come from a range of a file.
func (p place) within(path string, r cst.Range) func(*rtl.Cell) bool {
	return func(c *rtl.Cell) bool {
		return len(c.Srcs) > 0 && r.Start <= c.Srcs[0].Start &&
			c.Srcs[0].End <= r.End &&
			p.d.FilePath(c.Srcs[0].File) == path
	}
}

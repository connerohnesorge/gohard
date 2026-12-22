package ide

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/connerohnesorge/gohard/v2/internal/constraint"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/impl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/server"
	"github.com/connerohnesorge/gohard/v2/internal/workspace"
)

// The implementation records of the project on its VHDL (#87):
// diagnostics on failing paths, lenses with resources and fmax, hovers
// with the fan-out and slack of a signal, and the critical paths.
//
// A record is about the text it was built from. Nothing is shown at a
// place in a file that changed since; what is about other files, or
// found by name as the lenses are, says that it is stale.

func init() { provide(server.FeatureCodeLens | server.FeatureCommands) }

// staleNote ends every text about a build that is older than its
// inputs.
const staleNote = "stale (edited since impl)"

// maxLate bounds the late registers of a target that get a diagnostic;
// the record lists the worst first, and all of them.
const maxLate = 100

// build is a record with what changed since.
type build struct {
	*impl.Record
	// changed are the inputs with another text now, or none.
	changed map[string]bool
	// rewired reports that the design is of other files now: one that
	// was added has a unit of it.
	rewired bool
	// unchecked are the inputs the server does not read.
	unchecked []string
}

func (b build) stale() bool { return len(b.changed) > 0 || b.rewired }

// note adds what a reader has to know about the age of b to s.
func (b build) note(s string) string {
	if b.stale() {
		s += " · " + staleNote
	}
	if len(b.unchecked) > 0 {
		s += " · not compared: " + strings.Join(b.unchecked, ", ")
	}
	return s
}

// records are the parsed records, by hash; nil for one that cannot be
// read.
type records struct {
	mu   sync.Mutex
	byID map[string]*impl.Record
}

// builds returns the records of snap, by target.
func (a *Analyzer) builds(an *Analysis) []build {
	snap := an.Snap
	a.records.mu.Lock()
	defer a.records.mu.Unlock()
	byRel := map[string]*server.Document{}
	var docs []*server.Document
	for _, d := range snap.Documents() {
		if server.IsRecord(d.Rel) {
			docs = append(docs, d)
		}
		byRel[d.Rel] = d
	}
	now := map[string]*impl.Record{}
	var out []build
	for _, d := range docs {
		id := d.SHA256()
		r, ok := a.records.byID[id]
		if !ok {
			r, _ = impl.Unmarshal(d.Text())
		}
		if now[id] = r; r == nil {
			continue
		}
		b := build{Record: r, changed: map[string]bool{}}
		for _, in := range r.Inputs {
			if in.Role == impl.RoleReport {
				continue // the record is what it said
			}
			d, ok := byRel[in.Path]
			if in.Role == impl.RoleConfig {
				d, _ = snap.ConfigDocument()
				ok = d != nil
			}
			switch {
			case ok && d.SHA256() != in.SHA256,
				!ok && readable(in.Path):
				b.changed[in.Path] = true
			case !ok:
				b.unchecked = append(b.unchecked, in.Path)
			}
		}
		b.rewired = an.otherFiles(r)
		out = append(out, b)
	}
	a.records.byID = now
	slices.SortStableFunc(out, func(x, y build) int {
		return strings.Compare(x.Target, y.Target)
	})
	return out
}

// readable reports whether the server has the text of an input file
// that is there.
func readable(p string) bool {
	return filepath.IsLocal(filepath.FromSlash(p)) && (workspace.
		IsVHDL(p) || constraint.FormatOf(p) != constraint.FormatNone)
}

// implDiagnostics adds the diagnostics of the records to ds.
func (a *Analyzer) implDiagnostics(an *Analysis,
	ds []server.FileDiagnostics,
) []server.FileDiagnostics {
	var add []diag.Diagnostic
	for _, b := range a.builds(an) {
		for _, p := range b.CriticalPaths {
			if d, ok := b.failing(an, p); ok && p.Fails() {
				add = append(add, d)
			}
		}
		for _, l := range b.Late[:min(len(b.Late), maxLate)] {
			sp, ok := b.first(l.Spans)
			if !ok {
				continue
			}
			d := diag.New(diag.ImplLateRegister, name(l.Signal, l.Net),
				ns(-l.SlackNS), b.clock(l.Clock), b.Target)
			if l.Approximate {
				d.Message += " (approximate: found by its name)"
			}
			d.Message = b.note(d.Message)
			add = append(add, placed(d, sp))
		}
	}
	if len(add) == 0 {
		return ds
	}
	by := map[string][]diag.Diagnostic{}
	for _, f := range ds {
		by[f.URI] = slices.Clone(f.Diagnostics)
	}
	for _, f := range group(an, diag.Normalize(add)) {
		by[f.URI] = append(by[f.URI], f.Diagnostics...)
	}
	out := make([]server.FileDiagnostics, 0, len(by))
	for _, uri := range slices.Sorted(maps.Keys(by)) {
		out = append(out, server.FileDiagnostics{URI: uri,
			Diagnostics: by[uri]})
	}
	return out
}

func placed(d diag.Diagnostic, s impl.Span) diag.Diagnostic {
	d = d.At(s.Path, s.Line, s.Column)
	d.EndLine, d.EndCol = s.EndLine, s.EndColumn
	return d
}

// first is the first of ss whose file is as it was.
func (b build) first(ss []impl.Span) (impl.Span, bool) {
	i := slices.IndexFunc(ss, func(s impl.Span) bool {
		return !b.changed[s.Path]
	})
	if i < 0 {
		return impl.Span{}, false
	}
	return ss[i], true
}

// clock names a clock as the VHDL does, if it does.
func (b build) clock(net string) string {
	for _, c := range b.Clocks {
		if c.Net == net && c.Signal != "" {
			return c.Signal
		}
	}
	return net
}

// failing is the diagnostic of a path that is too slow: at the register
// that starts it, or the nearest thing with a place, with the steps of
// the path as related places.
func (b build) failing(an *Analysis, p impl.Path) (diag.Diagnostic,
	bool,
) {
	var none diag.Diagnostic
	i := slices.IndexFunc(b.Clocks, func(c impl.Clock) bool {
		return c.Net == p.Clock
	})
	if i < 0 {
		return none, false
	}
	c := b.Clocks[i]
	var places [][]impl.Span
	for _, r := range []*impl.Register{p.Start, p.End} {
		if r != nil {
			places = append(places, r.Spans)
		}
	}
	for _, h := range p.Hops {
		places = append(places, h.Spans)
	}
	var sp impl.Span
	ok := false
	for _, ss := range places {
		if len(ss) == 0 {
			continue
		}
		// An end in a file that changed is not moved to another place.
		if sp, ok = b.first(ss); !ok {
			return none, false
		}
		break
	}
	if u := an.entity(b.Top); !ok && u != nil {
		if b.changed[u.File.Path] {
			return none, false
		}
		l, col := u.File.Lines.LineCol(u.Decl.Span.Start)
		sp = impl.Span{Path: u.File.Path, Line: l, Column: col}
	} else if !ok {
		return none, false
	}
	d := diag.NewVariant(diag.ImplTiming, diag.OnPath,
		b.clock(c.Net)+" of target "+b.Target,
		mhz(c.AchievedMHz), mhz(c.ConstraintMHz))
	d.Message += b.ends(p)
	d.Message = b.note(d.Message)
	d.Related = b.steps(p)
	return placed(d, sp), true
}

// ends says where p goes from and to, and how much has no source.
func (b build) ends(p impl.Path) string {
	name := func(r *impl.Register) string {
		if r == nil {
			return "a pin"
		}
		s := name(r.Signal, r.Net)
		if r.Approximate {
			s += " (approximate)"
		}
		return s
	}
	s := "; " + name(p.Start) + " to " + name(p.End) + ", " +
		ns(p.DelayNS) + " ns"
	n := 0
	for _, h := range p.Hops {
		if len(h.Spans) == 0 {
			n++
		}
	}
	if n > 0 {
		s += ", " + strconv.Itoa(n) + " of " + strconv.Itoa(len(
			p.Hops)) + " steps have no VHDL source"
	}
	return s
}

// steps are the places p goes through. Steps in a row from the same
// places are one; steps without a place are told by the one before.
func (b build) steps(p impl.Path) []diag.Related {
	var out []diag.Related
	t := 0.0
	for i := 0; i < len(p.Hops); {
		h := p.Hops[i]
		j, d := i, 0.0
		for ; j < len(p.Hops) && slices.Equal(p.Hops[j].Spans, h.Spans) &&
			p.Hops[j].Signal == h.Signal; j++ {
			d += p.Hops[j].DelayNS
		}
		t += d
		i = j
		if len(h.Spans) == 0 {
			if len(out) > 0 {
				out[len(out)-1].Message += ", then " + ns(d) +
					" ns without a VHDL source"
			}
			continue
		}
		msg := name(h.Signal, h.Net) + ": " + ns(d) + " ns, " + ns(t) +
			" ns from the start"
		if h.Approximate {
			msg += " (approximate: found by its name)"
		}
		for _, s := range h.Spans {
			if !b.changed[s.Path] {
				out = append(out, diag.Related{Path: s.Path,
					Line: s.Line, Col: s.Column, EndLine: s.EndLine,
					EndCol: s.EndColumn, Message: msg})
				msg = name(h.Signal, h.Net) + ": the same step"
			}
		}
	}
	return out
}

func name(signal, net string) string {
	if signal != "" {
		return signal
	}
	// GoHard's netlists name registers without a signal $q$NAME, and
	// escape the characters that other tools split names at.
	if s, err := url.PathUnescape(net); err == nil {
		net = strings.TrimPrefix(s, "$q$")
	}
	return cmp.Or(net, "a cell")
}

func ns(v float64) string  { return strconv.FormatFloat(v, 'f', 2, 64) }
func mhz(v float64) string { return strconv.FormatFloat(v, 'f', 2, 64) }

// hierarchies are the instances of an analysis below each top a record
// names, by path.
type hierarchies struct {
	mu    sync.Mutex
	byTop map[string]map[string]*hier.Instance
	// files are the paths of the files of each top.
	files map[string]map[string]bool
}

// otherFiles reports that the top of r needs other VHDL files than r was
// built from.
func (an *Analysis) otherFiles(r *impl.Record) bool {
	was := map[string]bool{}
	for _, in := range r.Inputs {
		if in.Role == "vhdl" {
			was[in.Path] = true
		}
	}
	top := strings.ToLower(r.Top)
	in := an.instances(top)[top]
	if in == nil || in.Entity.Unit == nil || len(was) == 0 {
		return false // a netlist, or an input that is gone
	}
	h := an.tops
	h.mu.Lock()
	defer h.mu.Unlock()
	now, ok := h.files[top]
	if !ok {
		now = map[string]bool{}
		for _, f := range impl.Files(an.Result, in.Entity.Unit) {
			now[f.Path] = true
		}
		if h.files == nil {
			h.files = map[string]map[string]bool{}
		}
		h.files[top] = now
	}
	return !maps.Equal(was, now)
}

func (an *Analysis) instances(top string) map[string]*hier.Instance {
	h := an.tops
	if an.Result == nil || h == nil {
		return nil
	}
	top = strings.ToLower(top)
	h.mu.Lock()
	defer h.mu.Unlock()
	if m, ok := h.byTop[top]; ok {
		return m
	}
	m := map[string]*hier.Instance{}
	var walk func(in *hier.Instance)
	walk = func(in *hier.Instance) {
		if in.Kind == hier.KindEntity && in.Entity != nil {
			m[in.Path] = in
		}
		for _, c := range in.Children {
			walk(c)
		}
	}
	for _, t := range hier.Build(an.Result, hier.Options{
		Tops: []string{top}}).Tops {
		walk(t)
	}
	if h.byTop == nil {
		h.byTop = map[string]map[string]*hier.Instance{}
	}
	h.byTop[top] = m
	return m
}

// CodeLens implements server.Analyzer: what the last build used, above
// each architecture, where the counts and estimates of the same hardware
// are (HardwareLenses), and above each instantiation.
func (a *Analyzer) CodeLens(snap *server.Snapshot, uri string,
) server.Task[[]server.Lens] {
	return Query(a, snap, func(an *Analysis) []server.Lens {
		path, ok := an.Path(uri)
		if !ok || an.Result == nil {
			return nil
		}
		var out []server.Lens
		for _, b := range a.builds(an) {
			out = append(out, b.lenses(an, path)...)
		}
		slices.SortStableFunc(out, func(x, y server.Lens) int {
			return cmp.Compare(x.Span.Start, y.Span.Start)
		})
		return out
	})
}

func (b build) lenses(an *Analysis, path string) []server.Lens {
	insts := an.instances(b.Top)
	by := map[*sema.Decl][]impl.InstanceUse{}
	var order []*sema.Decl
	add := func(d *sema.Decl, u impl.InstanceUse) {
		if d == nil || d.File == nil || d.File.Path != path {
			return
		}
		if by[d] == nil {
			order = append(order, d)
		}
		// An entity in itself is counted once.
		for _, o := range by[d] {
			if strings.HasPrefix(u.Path, o.Path+".") {
				return
			}
		}
		by[d] = append(by[d], u)
	}
	for _, u := range b.Instances {
		in := insts[u.Path]
		if in == nil {
			continue
		}
		if in.Arch != nil {
			add(in.Arch.Decl, u)
		}
		if in.Stmt != nil {
			add(in.Stmt.Label, u)
		}
	}
	var out []server.Lens
	for _, d := range order {
		l := server.Lens{Span: Span(d.Span)}
		us := by[d]
		s := "impl " + b.Target + ": "
		if len(us) > 1 {
			s += strconv.Itoa(len(us)) + " instances, "
		}
		s += resources(us)
		if len(b.Instances) > 0 && us[0].Path == b.Instances[0].Path {
			for _, c := range b.Clocks {
				s += " · "
				if len(b.Clocks) > 1 {
					s += b.clock(c.Net) + " "
				}
				s += "fmax " + mhz(c.AchievedMHz) + " MHz (target " +
					mhz(c.ConstraintMHz) + ")"
			}
			if len(b.CriticalPaths) > 0 {
				l.Command = server.CmdCriticalPath
				l.Args = b.pathArgs()
			}
		}
		l.Title = b.note(s)
		out = append(out, l)
	}
	return out
}

func (b build) pathArgs() []json.RawMessage {
	v, _ := json.Marshal(server.CriticalPathArgs{Target: b.Target})
	return []json.RawMessage{v}
}

// kinds are the resources a lens shows, by the prefix of the cell
// types that are one. Carry chains, buffers and pins are in the record
// only.
var kinds = []struct {
	name     string
	prefixes []string
}{
	{"LUT4", []string{"SB_LUT4", "LUT4"}},
	{"LUT", []string{"LUT"}},
	{"CCU2C", []string{"CCU2C"}},
	{"ALU", []string{"ALU"}},
	{"FF", []string{"SB_DFF", "TRELLIS_FF", "DFF", "FF"}},
	{"BRAM", []string{"SB_RAM", "DP16KD", "PDPW16KD", "SDP", "DPB",
		"DPX9B", "SPX9", "SP", "pROM", "BRAM"}},
	{"RAM", []string{"TRELLIS_DPR16X4", "RAM16"}},
	{"SPRAM", []string{"SB_SPRAM"}},
	{"DSP", []string{"SB_MAC16", "MULT", "ALU54B", "DSP"}},
	{"logic cells", []string{"logic cells"}},
}

// kind is the longest prefix's; "" for a cell that is not shown.
func kind(cell string) string {
	best, n := "", 0
	for _, k := range kinds {
		for _, p := range k.prefixes {
			if len(p) > n && strings.HasPrefix(cell, p) {
				best, n = k.name, len(p)
			}
		}
	}
	return best
}

func resources(us []impl.InstanceUse) string {
	sum := map[string]int{}
	partial := ""
	for _, u := range us {
		for _, c := range u.Cells {
			sum[kind(c.Type)] += c.Count
		}
		if u.Partial {
			partial = "≥ "
		}
	}
	var out []string
	for _, k := range kinds {
		if n := sum[k.name]; n > 0 {
			out = append(out, partial+strconv.Itoa(n)+" "+k.name)
		}
	}
	if len(out) == 0 {
		return "no logic"
	}
	return strings.Join(out, " · ")
}

// implHover adds the fan-out and the slack of the signal at q to its
// hover.
func (a *Analyzer) implHover(an *Analysis, q server.Query,
	h *server.Hover,
) *server.Hover {
	t, ok := an.At(q)
	if h == nil || !ok || t.Decl == nil || t.Decl.File == nil ||
		t.Decl.File.Bundled {
		return h
	}
	d := t.Decl
	if d.Kind != sema.DeclSignal && d.Kind != sema.DeclPort {
		return h
	}
	line, col := d.File.Lines.LineCol(d.Span.Start)
	out := *h
	for _, b := range a.builds(an) {
		if b.changed[d.File.Path] {
			continue
		}
		n, fan := 0, 0
		var slack *float64
		for _, s := range b.Signals {
			if s.Span.Path != d.File.Path || s.Span.Line != line ||
				s.Span.Column != col {
				continue
			}
			n++
			fan = max(fan, s.Fanout)
			if s.SlackNS != nil && (slack == nil ||
				*s.SlackNS < *slack) {
				slack = s.SlackNS
			}
		}
		if n == 0 {
			continue
		}
		s := "**impl " + b.Target + "**: fan-out " + strconv.Itoa(fan)
		if slack != nil {
			s += " · worst slack " + ns(*slack) + " ns"
		}
		if n > 1 {
			s += " · worst of " + strconv.Itoa(n) + " instances"
		}
		out.Markdown += "\n\n" + b.note(s)
	}
	return &out
}

// CriticalPaths implements server.Analyzer.
func (a *Analyzer) CriticalPaths(snap *server.Snapshot, target string,
) server.Task[[]server.TimingPath] {
	return Query(a, snap, func(an *Analysis) []server.TimingPath {
		var out []server.TimingPath
		for _, b := range a.builds(an) {
			if target != "" && target != b.Target {
				continue
			}
			for _, p := range b.CriticalPaths {
				out = append(out, b.timing(an, p))
			}
		}
		return out
	})
}

func (b build) timing(an *Analysis, p impl.Path) server.TimingPath {
	out := server.TimingPath{Target: b.Target, Clock: b.clock(p.Clock),
		From: p.From, To: p.To, DelayNS: p.DelayNS, SlackNS: p.SlackNS,
		Stale: b.stale()}
	t := 0.0
	for _, h := range p.Hops {
		t += h.DelayNS
		v := server.TimingHop{Name: name(h.Signal, cmp.Or(h.Net,
			h.To.Cell, h.From.Cell)), Type: h.Type, DelayNS: h.DelayNS,
			ArrivalNS: round(t), Approximate: h.Approximate}
		sp, ok := b.first(h.Spans)
		switch {
		case len(h.Spans) == 0:
			v.Missing = "no VHDL source"
		case !ok:
			v.Missing = h.Spans[0].Path + " was edited since impl"
		default:
			l, found := an.place(sp)
			if v.Location = l; !found {
				v.Missing = sp.Path + " is not in the project"
			}
		}
		out.Hops = append(out.Hops, v)
	}
	return out
}

// round drops the noise of adding up times in picoseconds.
func round(ns float64) float64 {
	v, _ := strconv.ParseFloat(strconv.FormatFloat(ns, 'f', 3, 64), 64)
	return v
}

// place is the location of a span of a record.
func (an *Analysis) place(s impl.Span) (*server.Location, bool) {
	uri, ok := an.URI(s.Path)
	if !ok {
		return nil, false
	}
	d, ok := an.Snap.Document(uri)
	if !ok {
		return nil, false
	}
	start, _ := d.Index().OffsetOf(s.Line, s.Column)
	end := start
	if s.EndLine > 0 {
		end, _ = d.Index().OffsetOf(s.EndLine, s.EndColumn)
	}
	return &server.Location{URI: uri, Span: server.Span{Start: start,
		End: max(start, end)}}, true
}

// pathActions offers the critical path of each target that goes through
// the lines of r.
func (a *Analyzer) pathActions(an *Analysis, uri string, r server.Span,
) []server.CodeAction {
	path, ok := an.Path(uri)
	if !ok {
		return nil
	}
	d, _ := an.Snap.Document(uri)
	from, _ := d.Index().LineCol(r.Start)
	to, _ := d.Index().LineCol(r.End)
	touches := func(s impl.Span) bool {
		return s.Path == path && s.Line <= to &&
			max(s.Line, s.EndLine) >= from
	}
	var out []server.CodeAction
	for _, b := range a.builds(an) {
		if b.changed[path] || !slices.ContainsFunc(b.CriticalPaths,
			func(p impl.Path) bool {
				return slices.ContainsFunc(p.Hops, func(h impl.Hop) bool {
					return slices.ContainsFunc(h.Spans, touches)
				})
			}) {
			continue
		}
		out = append(out, server.CodeAction{
			Title: "Show critical path of target " + b.Target,
			Kind:  server.ActionSource, Command: server.CmdCriticalPath,
			Args: b.pathArgs()})
	}
	return out
}

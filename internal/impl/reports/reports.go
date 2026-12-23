// Package reports reads the reports that a vendor's place and route
// tool wrote into the implementation record (#90), so that the editor
// shows them as it shows a build of gohard impl. GoHard starts no such
// tool and changes none of its files.
//
// The formats are read as their public documentation shows them:
//
//   - Quartus Prime, the text report files NAME.sta.rpt (timing) and
//     NAME.fit.rpt (resources), and what report_timing writes to a .rpt
//     file: tables of "; a ; b ;" lines;
//   - Gowin EDA, the timing report NAME_tr_content.html and the place
//     and route report NAME.rpt.html: HTML tables (SUG940 chapter 4,
//     SUG100 chapter 6).
//
// A table is known by its title and by the names in its head, never by
// its position, and what a report does not have is left out of the
// record.
package reports

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/impl"
)

// Frontend is the front end that a record made from reports names.
const Frontend = "reports"

// File is one report.
type File struct {
	Path string
	Data []byte
}

// Options are what the reports do not say.
type Options struct {
	// Target names the folder of the record; "" is the vendor's name.
	Target string
	Gohard string
	// Top is the top-level entity.
	Top       string
	Signals   []impl.Signal
	Instances []impl.Instance
}

// Read makes a record of the reports of one build. The caller adds the
// inputs. An error says what is wrong with the files.
func Read(files []File, o Options) (*impl.Record, error) {
	b := builder{Options: o, signals: map[string]impl.Signal{},
		clocks: map[string]*clock{}}
	for _, s := range o.Signals {
		key := strings.ToLower(s.Path)
		if _, ok := b.signals[key]; !ok && key != "" {
			b.signals[key] = s
		}
	}
	for _, f := range files {
		var v vendor
		switch text := string(f.Data); {
		case strings.Contains(text, "<table"):
			v = gowin{}
		case strings.Contains(text, "\n; "):
			v = quartus{}
		}
		if v == nil || !v.read(&b, f.Data) {
			return nil, fmt.Errorf("%s is not a report GoHard reads: a "+
				".sta.rpt or .fit.rpt of Quartus, or a "+
				"_tr_content.html or .rpt.html of Gowin EDA", f.Path)
		}
		if b.vendor != nil && b.vendor != v {
			return nil, fmt.Errorf("%s is of %s, the report before it "+
				"of %s; a record is of one build", f.Path, v.name(),
				b.vendor.name())
		}
		if b.problem != "" {
			return nil, fmt.Errorf("%s is for %s", f.Path, b.problem)
		}
		b.vendor = v
	}
	if b.vendor == nil {
		return nil, errors.New("there is no report to read")
	}
	return b.record(), nil
}

type vendor interface {
	// name is that of the tool in the record.
	name() string
	// read adds what a report says to b, or returns false if it is none
	// of the vendor.
	read(b *builder, data []byte) bool
	// path turns a name of the netlist into the path below the top of
	// the VHDL signal it may be called after, with the names to try
	// after it when there is none.
	path(cell string) []string
}

// table is a table of a report: what is written above it, its head and
// its rows. Rows can be shorter than the head.
type table struct {
	title string
	// under is the text since the table before.
	under string
	head  []string
	rows  [][]string
}

// column is the index of the first of names in the head, or -1.
func (t table) column(names ...string) int {
	for _, n := range names {
		if i := slices.IndexFunc(t.head, func(h string) bool {
			return strings.EqualFold(h, n)
		}); i >= 0 {
			return i
		}
	}
	return -1
}

func cell(row []string, i int) string {
	if i < 0 || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

var numberRE = regexp.MustCompile(
	`^-?(?:[0-9]{1,3}(?:,[0-9]{3})+|[0-9]+)(\.[0-9]+)?`)

// number reads the number s starts with: "1,234", "12.5 (3.0)" and
// "100.000(MHz)" are ones, "71,44" is not: taken for a thousand it would
// make a clock fast.
func number(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	m := numberRE.FindString(s)
	if rest := s[len(m):]; rest != "" &&
		strings.ContainsRune(",0123456789", rune(rest[0])) {
		return 0, false
	}
	v, err := strconv.ParseFloat(strings.ReplaceAll(m, ",", ""), 64)
	return v, err == nil && math.Abs(v) < 1e12
}

// frequency reads "71.44 MHz" in MHz; a number without a unit is one.
func frequency(s string) (float64, bool) {
	v, ok := number(s)
	switch s = strings.ToLower(s); {
	case strings.Contains(s, "ghz"):
		v *= 1000
	case strings.Contains(s, "khz"):
		v /= 1000
	}
	return v, ok
}

func count(s string) int {
	v, _ := number(s)
	return int(math.Ceil(max(v, 0)))
}

var usageRE = regexp.MustCompile(`^([0-9][0-9,]*) ?/ ?([0-9][0-9,]*)`)

// clock is what the reports say of one clock in MHz, zero if they do
// not.
type clock struct {
	achieved, allowed float64
}

// step is a row of an arrival path.
type step struct {
	kind string // of impl.Hop
	ns   float64
	node pin
}

type pin struct{ cell, port string }

// path is one setup path. steps are known of some only.
type path struct {
	from, to           string // cells
	fromClock, toClock string // events, "posedge clk" or just "clk"
	slack, delay       float64
	steps              []step
}

type builder struct {
	Options
	vendor  vendor
	signals map[string]impl.Signal
	version string
	part    impl.Part
	clocks  map[string]*clock
	paths   []path
	used    []impl.Utilization
	cells   []impl.CellCount // of the top
	below   []impl.InstanceUse
	// device is what a report was made for, problem why another one is
	// not of the same build.
	device, problem string
}

// madeFor notes the device of a report.
func (b *builder) madeFor(device string) {
	if b.device != "" && !strings.EqualFold(b.device, device) {
		b.problem = device + ", the report before it for " + b.device
	}
	b.device = device
	b.part.Name, b.part.Device = device, device
}

func (b *builder) clock(name string) *clock {
	c := b.clocks[name]
	if c == nil {
		c = &clock{}
		b.clocks[name] = c
	}
	return c
}

// use adds a row such as "1,234 / 56,789 ( 2 % )" to the utilization.
func (b *builder) use(name, text string) {
	m := usageRE.FindStringSubmatch(strings.TrimSpace(text))
	if m == nil || slices.ContainsFunc(b.used,
		func(u impl.Utilization) bool { return u.Bel == name }) {
		return
	}
	b.used = append(b.used, impl.Utilization{Bel: name,
		Used: count(m[1]), Available: count(m[2])})
}

func ps(x float64) float64 { return math.Round(x*1000) / 1000 }

// same is how near two slacks of one path are: a report gives slacks with
// three decimals.
const same = 0.0015

func (b *builder) record() *impl.Record {
	r := &impl.Record{Schema: impl.Schema, Gohard: b.Gohard,
		Target: cmp.Or(b.Target, b.vendor.name()), Top: b.Top,
		Generics: []string{}, Part: b.part, Frontend: Frontend,
		Inputs: []impl.Input{}, Commands: [][]string{},
		Tools: []impl.Tool{{Name: b.vendor.name(), Version: b.version}},
		Ports: []impl.Port{}, Cells: []impl.CellCount{},
		Utilization: append([]impl.Utilization{}, b.used...),
		Clocks:      []impl.Clock{}, CriticalPaths: []impl.Path{},
		Late: []impl.LateRegister{}, Signals: []impl.SignalUse{},
		Instances: []impl.InstanceUse{}}
	r.Cells = append(r.Cells, b.cells...)
	for _, n := range slices.Sorted(maps.Keys(b.clocks)) {
		c := b.clocks[n]
		if c.achieved <= 0 || c.allowed <= 0 {
			continue // no path is between registers of this clock
		}
		out := impl.Clock{Net: n, AchievedMHz: ps(c.achieved),
			ConstraintMHz: ps(c.allowed),
			Met:           c.achieved >= c.allowed}
		if s, ok := b.signals[strings.ToLower(n)]; ok {
			out.Signal = s.Path
		}
		r.Clocks = append(r.Clocks, out)
	}
	b.critical(r)
	b.late(r)
	b.instances(r)
	return r
}

// edge is the clock of an event.
func edge(event string) string {
	if _, net, ok := strings.Cut(event, " "); ok {
		return net
	}
	return event
}

// critical adds the worst path between each pair of clocks, with its
// steps if some report has them.
func (b *builder) critical(r *impl.Record) {
	worst := map[[2]string]path{}
	for _, p := range b.paths {
		k := [2]string{p.fromClock, p.toClock}
		w, ok := worst[k]
		if !ok || p.slack < w.slack-same || p.slack < w.slack+same &&
			w.steps == nil && p.steps != nil && p.from == w.from &&
			p.to == w.to {
			worst[k] = p
		}
	}
	for _, k := range slices.SortedFunc(maps.Keys(worst),
		func(x, y [2]string) int {
			return slices.Compare(x[:], y[:])
		}) {
		p := worst[k]
		q := impl.Path{From: p.fromClock, To: p.toClock,
			Clock: edge(p.toClock), Hops: []impl.Hop{}}
		q.Start, q.End = b.register(p.from), b.register(p.to)
		steps := p.steps
		prev := pin{cell: p.from}
		if len(steps) == 0 {
			steps = []step{{"path", p.delay, pin{cell: p.to}}}
		}
		for _, s := range steps {
			h := impl.Hop{Type: s.kind, DelayNS: ps(s.ns),
				From: impl.Pin{Cell: prev.cell, Port: prev.port},
				To:   impl.Pin{Cell: s.node.cell, Port: s.node.port}}
			// A wire is named after what drives it.
			named := s.node.cell
			if s.kind == "routing" {
				named = prev.cell
			}
			h.Spans, h.Signal = []impl.Span{}, ""
			if g, ok := b.signal(named); ok {
				h.Signal, h.Approximate = g.Path, true
				h.Spans = append(h.Spans, g.Span)
			}
			q.Hops = append(q.Hops, h)
			q.DelayNS += s.ns
			prev = s.node
		}
		q.DelayNS = ps(q.DelayNS)
		if edge(p.fromClock) == edge(p.toClock) {
			slack, need := ps(p.slack), ps(p.slack+q.DelayNS)
			q.SlackNS, q.RequiredNS = &slack, &need
		}
		r.CriticalPaths = append(r.CriticalPaths, q)
	}
}

// signal is the signal a cell is named after.
func (b *builder) signal(cell string) (impl.Signal, bool) {
	for _, p := range b.vendor.path(cell) {
		if s, ok := b.signals[strings.ToLower(p)]; ok {
			return s, true
		}
	}
	return impl.Signal{}, false
}

func (b *builder) register(cell string) *impl.Register {
	r := &impl.Register{Cell: cell, Net: cell, Spans: []impl.Span{}}
	if s, ok := b.signal(cell); ok {
		r.Signal, r.Approximate = s.Path, true
		r.Spans = append(r.Spans, s.Span)
	}
	return r
}

// late adds the registers at the ends of the paths that fail.
func (b *builder) late(r *impl.Record) {
	type key struct{ signal, cell string }
	at := map[key]int{}
	bits := map[string]bool{}
	for _, p := range b.paths {
		if p.slack >= 0 {
			continue
		}
		g := *b.register(p.to)
		k := key{signal: g.Signal}
		if g.Signal == "" {
			k.cell = p.to
		}
		i, ok := at[k]
		if !ok {
			i = len(r.Late)
			at[k] = i
			r.Late = append(r.Late, impl.LateRegister{Register: g,
				Clock: edge(p.toClock), SlackNS: ps(p.slack)})
		}
		l := &r.Late[i]
		if !bits[p.to] {
			bits[p.to] = true
			l.Bits++
		}
		if ps(p.slack) < l.SlackNS {
			l.Register, l.SlackNS = g, ps(p.slack)
			l.Clock = edge(p.toClock)
		}
	}
	slices.SortFunc(r.Late, func(x, y impl.LateRegister) int {
		return cmp.Or(cmp.Compare(x.SlackNS, y.SlackNS),
			cmp.Compare(x.Cell, y.Cell))
	})
}

// instances adds the top and the instances of the design the reports
// count cells for.
func (b *builder) instances(r *impl.Record) {
	top := strings.ToLower(b.Top)
	known := map[string]impl.Instance{}
	for _, in := range b.Instances {
		known[strings.ToLower(in.Path)] = in
	}
	add := func(path string, cells []impl.CellCount) {
		in, ok := known[path]
		if ok || path == top {
			r.Instances = append(r.Instances, impl.InstanceUse{
				Path: cmp.Or(in.Path, path), Entity: in.Entity,
				Cells: append([]impl.CellCount{}, cells...)})
			delete(known, path)
		}
	}
	add(top, b.cells)
	for _, u := range b.below {
		if u.Path != "" {
			add(top+"."+strings.ToLower(u.Path), u.Cells)
		}
	}
}

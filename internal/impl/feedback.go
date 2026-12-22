package impl

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
)

// What the editor shows of a build on the VHDL (#87): the registers at
// the ends of the critical paths and their slack, the registers that
// are late, what each instance uses and the fan-out of the signals. It
// goes into the record, so an editor reads neither the netlist nor
// nextpnr's report.

// clockEvent splits an event of nextpnr such as "posedge clk"; an
// asynchronous one is "<async>".
func clockEvent(s string) (edge, net string, ok bool) {
	edge, net, ok = strings.Cut(s, " ")
	return edge, net, ok && (edge == "posedge" || edge == "negedge")
}

// required is the time in ns between two clock events, if they are of
// one clock with a constraint: a period, or half of it from one edge to
// the other, as nextpnr counts it.
func (r *report) required(from, to string) (float64, bool) {
	e1, n1, ok1 := clockEvent(from)
	e2, n2, ok2 := clockEvent(to)
	f := r.Fmax[n2].Constraint
	if !ok1 || !ok2 || n1 != n2 || !(f > 0) {
		return 0, false
	}
	if e1 != e2 {
		f *= 2
	}
	return 1000 / f, true
}

// ends sets what q says about its ends and its slack. q.DelayNS is not
// rounded yet.
func (r *report) ends(l *locator, q *Path) {
	if _, net, ok := clockEvent(q.To); ok {
		q.Clock = net
	}
	if t, ok := r.required(q.From, q.To); ok {
		q.RequiredNS, q.SlackNS = ptr(ps(t)), ptr(ps(t-q.DelayNS))
	}
	n := len(q.Hops)
	if n == 0 {
		return
	}
	if first := q.Hops[0]; first.Type == "clk-to-q" {
		cell := ""
		if n > 1 {
			cell = l.netlist.driver[l.netlist.bitOf(q.Hops[1].Net)]
		}
		if cell == "" {
			cell = l.netlist.sequential(first.From.Cell)
		}
		q.Start = l.register(cell, first.From.Cell)
	}
	if last := q.Hops[n-1]; last.Type == "setup" {
		q.End = l.register(l.netlist.sequential(last.To.Cell),
			last.To.Cell)
	}
}

func ptr(f float64) *float64 { return &f }

// bitOf is the bit of a net name, or constant.
func (n *netlist) bitOf(net string) bit {
	if b, ok := n.nets[net]; ok {
		return b
	}
	return constant
}

// sequential is the clocked cell of the mapped netlist in the placed
// cell name: that cell, or the register whose data input the LUT packed
// with it drives. It is "" when there is none.
func (n *netlist) sequential(name string) string {
	c, ok := n.top.Cells[name]
	for i := 0; !ok && i < len(packedSuffixes); i++ {
		if base, cut := strings.CutSuffix(name, packedSuffixes[i]); cut {
			if c, ok = n.top.Cells[base]; ok {
				name = base
			}
		}
	}
	if !ok {
		return ""
	}
	if !isLogic(c.Type) {
		return name
	}
	for _, b := range n.outputs(c) {
		if r := n.regs[b]; r != "" {
			return r
		}
	}
	return ""
}

// outputs are the bits c drives, in the order of its port names.
func (n *netlist) outputs(c jsonCell) []bit {
	var out []bit
	for _, port := range sortedKeys(c.Connections) {
		if c.Directions[port] != "output" {
			continue
		}
		for _, b := range c.Connections[port] {
			if b != constant {
				out = append(out, b)
			}
		}
	}
	return out
}

// isLogic reports a cell type without a clock.
func isLogic(typ string) bool {
	for _, p := range []string{"SB_LUT4", "SB_CARRY", "LUT", "CCU2",
		"PFUMX", "L6MUX", "ALU", "MUX2", "$", "INV", "GND", "VCC"} {
		if strings.HasPrefix(typ, p) {
			return true
		}
	}
	return false
}

// register describes the clocked cell of the netlist; placed is the
// name to give when cell is "".
func (l *locator) register(cell, placed string) *Register {
	r := &Register{Cell: cmp.Or(cell, placed), Spans: []Span{}}
	c, ok := l.netlist.top.Cells[cell]
	if !ok {
		return r
	}
	var decl Span
	for _, b := range l.netlist.outputs(c) {
		s, net, ok := l.signalOf(b, c)
		if r.Net == "" {
			r.Net = net
		}
		if ok && isRegister(c.Type) {
			r.Net, r.Signal, decl = net, s.path(), s.Span
		}
	}
	r.Spans = append(r.Spans, l.spans(c)...)
	if len(r.Spans) == 0 && r.Signal != "" {
		r.Spans, r.Approximate = append(r.Spans, decl), true
	}
	return r
}

func (l *locator) spans(c jsonCell) []Span {
	return parseSrc(src(c.Attributes),
		func(p string) bool { return l.inputs[p] })
}

// path is the path of s below the top.
func (s Signal) path() string { return cmp.Or(s.Path, s.Name) }

// signalOf is the VHDL signal one of whose bits is b, and the net name
// that says so, or some name of b. A bit has several when a port map
// joins them: one of the instance or else the file that c, the driver,
// is from wins, then one that is no port, then the first name.
func (l *locator) signalOf(b bit, c jsonCell) (Signal, string, bool) {
	owner, _ := c.Attributes["gohard.path"].(string)
	file := ""
	for _, s := range l.spans(c) {
		file = s.Path
	}
	var best Signal
	net, most := "", -1
	for _, name := range l.names[b] {
		s, ok := l.exact(name)
		if net == "" {
			net = name
		}
		score := 0
		scope := s.path()
		scope = scope[:strings.LastIndexByte(scope, '.')+1]
		if owner != "" && strings.HasPrefix(owner, scope) {
			score += 4 * (1 + len(scope))
		}
		if s.Span.Path == file {
			score += 2
		}
		if !s.Port {
			score++
		}
		if ok && score > most {
			best, net, most = s, name, score
		}
	}
	return best, net, most >= 0
}

// exact is the signal that is called what the net is, but for the bit.
func (l *locator) exact(net string) (Signal, bool) {
	low := strings.ToLower(net)
	if s, ok := l.signals[low]; ok {
		return s, true
	}
	i := strings.LastIndexByte(low, '[')
	if i <= 0 || !strings.HasSuffix(low, "]") {
		return Signal{}, false
	}
	s, ok := l.signals[low[:i]]
	return s, ok
}

// instances counts the cells of each instance with those below it. Only
// a netlist whose cells carry gohard.path says which instance a cell is
// of; a name does not, since the mapper gives a cell the name of any
// net it touches. The top has every cell.
func (n *netlist) instances(top string, all []Instance) []InstanceUse {
	out := []InstanceUse{}
	index := map[string]int{}
	for i, in := range all {
		if i == 0 || strings.HasPrefix(in.Path, all[0].Path+".") {
			index[strings.TrimPrefix(in.Path[len(all[0].Path):],
				".")] = i
		}
	}
	count := make([]map[string]int, len(all))
	partial := false
	for _, name := range sortedKeys(n.top.Cells) {
		c := n.top.Cells[name]
		if strings.HasPrefix(c.Type, "$") {
			continue
		}
		path, ok := c.Attributes["gohard.path"].(string)
		partial = partial || !ok
		for ok && path != "" {
			if i, known := index[path]; known && i > 0 {
				if count[i] == nil {
					count[i] = map[string]int{}
				}
				count[i][c.Type]++
			}
			path = path[:max(strings.LastIndexByte(path, '.'), 0)]
		}
	}
	for i, in := range all {
		u := InstanceUse{Path: in.Path, Entity: in.Entity,
			Cells: []CellCount{}, Partial: partial && i > 0}
		if i == 0 {
			u.Cells = n.cells()
		} else if count[i] == nil {
			continue
		}
		for _, t := range sortedKeys(count[i]) {
			u.Cells = append(u.Cells, CellCount{Type: t,
				Count: count[i][t]})
		}
		out = append(out, u)
	}
	if len(all) == 0 && top != "" {
		out = append(out, InstanceUse{Path: strings.ToLower(top),
			Cells: n.cells()})
	}
	return out
}

// fanout counts what reads each bit.
func (n *netlist) fanout() map[bit]int {
	out := map[bit]int{}
	for _, c := range n.top.Cells {
		if strings.HasPrefix(c.Type, "$") {
			continue
		}
		for port, bs := range c.Connections {
			for _, b := range bs {
				if c.Directions[port] == "input" && b != constant {
					out[b]++
				}
			}
		}
	}
	for _, p := range n.top.Ports {
		for _, b := range p.Bits {
			if p.Direction != "input" && b != constant {
				out[b]++
			}
		}
	}
	return out
}

// arrival is when data reaches one clocked input, counted from the edge
// of clock that launches it.
type arrival struct {
	cell, clock string
	ns          float64
}

// arrivals reads when data reaches the registers. nextpnr's detailed
// timing counts from the clock's source, so the time the clock takes to
// the launching register is in it; a critical path of the same clock,
// which the report has both ways, tells how much that is. An input that
// more than one clock domain reaches is left out: the report does not
// say which of its times is of which.
func (r *report) arrivals(paths []Path) []arrival {
	type pin struct{ cell, port string }
	type row struct {
		from, to string
		ns       float64
		n        int
	}
	at := map[pin]row{}
	var pins []pin
	for _, t := range r.NetTimings {
		for _, e := range t.Endpoints {
			if len(e.Delay) != 2 {
				continue
			}
			p := pin{e.Cell, e.Port}
			if at[p].n == 0 {
				pins = append(pins, p)
			}
			at[p] = row{t.Event, e.Event, e.Delay[1], at[p].n + 1}
		}
	}
	skew := map[string]float64{} // by launching event
	for _, p := range paths {
		if len(p.Hops) == 0 || p.Hops[len(p.Hops)-1].Type != "setup" {
			continue
		}
		last := p.Hops[len(p.Hops)-1]
		e := at[pin{last.To.Cell, last.To.Port}]
		if d := e.ns - (p.DelayNS - last.DelayNS); e.n == 1 &&
			e.from == p.From && e.to == p.To && d > -0.01 {
			skew[p.From] = max(d, 0)
		}
	}
	var out []arrival
	for _, p := range pins {
		e := at[p]
		late, ok := skew[e.from]
		if _, net, clocked := clockEvent(e.to); clocked && ok &&
			e.n == 1 {
			if _, ok := r.required(e.from, e.to); ok {
				// Half a period more or less is in the slack.
				ns := e.ns - late
				if a, _, _ := clockEvent(e.from); !strings.HasPrefix(
					e.to, a+" ") {
					ns += 500 / r.Fmax[net].Constraint
				}
				out = append(out, arrival{p.cell, net, ns})
			}
		}
	}
	return out
}

// registers lists the late registers and the signals of the netlist.
func (r *report) registers(l *locator, paths []Path) ([]LateRegister,
	[]SignalUse,
) {
	slack := map[bit]float64{} // by output of the register
	at := map[string]int{}
	late := []LateRegister{}
	note := func(reg *Register, clock string, ns float64) {
		for _, b := range l.netlist.outputs(
			l.netlist.top.Cells[reg.Cell]) {
			if old, ok := slack[b]; !ok || ns < old {
				slack[b] = ns
			}
		}
		if ns >= 0 {
			return
		}
		i, ok := at[reg.key()]
		if !ok {
			i = len(late)
			at[reg.key()] = i
			late = append(late, LateRegister{Register: *reg,
				Clock: clock, SlackNS: ns})
		}
		if ns < late[i].SlackNS {
			late[i].Register, late[i].SlackNS = *reg, ns
		}
	}
	cells := map[string]map[string]bool{} // late cells by key
	for _, a := range r.arrivals(paths) {
		reg := l.register(l.netlist.sequential(a.cell), a.cell)
		ns := ps(1000/r.Fmax[a.clock].Constraint - a.ns)
		note(reg, a.clock, ns)
		if ns < 0 {
			if cells[reg.key()] == nil {
				cells[reg.key()] = map[string]bool{}
			}
			cells[reg.key()][reg.Cell] = true
		}
	}
	for _, p := range paths {
		if p.End != nil && p.SlackNS != nil {
			note(p.End, p.Clock, *p.SlackNS)
		}
	}
	for i := range late {
		late[i].Bits = max(1, len(cells[late[i].key()]))
	}
	slices.SortFunc(late, func(a, b LateRegister) int {
		return cmp.Or(cmp.Compare(a.SlackNS, b.SlackNS),
			cmp.Compare(a.Cell, b.Cell))
	})
	uses := map[string]*SignalUse{}
	fanout := l.netlist.fanout()
	for _, name := range sortedKeys(l.netlist.nets) {
		s, ok := l.exact(name)
		if !ok {
			continue
		}
		u := uses[s.path()]
		if u == nil {
			u = &SignalUse{Signal: s.path(), Span: s.Span}
			uses[s.path()] = u
		}
		b := l.netlist.nets[name]
		u.Fanout = max(u.Fanout, fanout[b])
		if ns, ok := slack[b]; ok && (u.SlackNS == nil ||
			ns < *u.SlackNS) {
			u.SlackNS = &ns
		}
	}
	signals := []SignalUse{}
	for _, path := range sortedKeys(uses) {
		signals = append(signals, *uses[path])
	}
	return late, signals
}

// key is the same for the bits of one register: its signal, else its
// first place, else the cell.
func (r Register) key() string {
	if r.Signal != "" {
		return "signal " + r.Signal
	}
	for _, s := range r.Spans {
		return "span " + s.Path + ":" + strconv.Itoa(s.Line) + "." +
			strconv.Itoa(s.Column)
	}
	return "cell " + r.Cell
}

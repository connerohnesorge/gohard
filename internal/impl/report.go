package impl

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
)

// report is nextpnr's --report file. Only fmax and utilization are
// documented (nextpnr docs/report.md); the recorded outputs of
// tools/oracle pin the rest.
type report struct {
	Fmax map[string]struct {
		Achieved   float64 `json:"achieved"`
		Constraint float64 `json:"constraint"`
	} `json:"fmax"`
	Utilization map[string]struct {
		Used      int `json:"used"`
		Available int `json:"available"`
	} `json:"utilization"`
	CriticalPaths []struct {
		From string `json:"from"`
		To   string `json:"to"`
		Path []struct {
			Type    string    `json:"type"`
			Delay   float64   `json:"delay"`
			From    reportPin `json:"from"`
			To      reportPin `json:"to"`
			Net     string    `json:"net"`
			Sources []string  `json:"sources"`
		} `json:"path"`
	} `json:"critical_paths"`
	NetTimings []struct {
		Net       string `json:"net"`
		Event     string `json:"event"`
		Endpoints []struct {
			Cell  string    `json:"cell"`
			Port  string    `json:"port"`
			Event string    `json:"event"`
			Delay []float64 `json:"delay"` // least, most
		} `json:"endpoints"`
	} `json:"detailed_net_timings"`
}

type reportPin struct {
	Cell string `json:"cell"`
	Port string `json:"port"`
	Loc  []int  `json:"loc"`
}

func (p reportPin) pin() Pin {
	out := Pin{Cell: p.Cell, Port: p.Port}
	if len(p.Loc) == 2 {
		out.X, out.Y = p.Loc[0], p.Loc[1]
	}
	return out
}

func parseReport(data []byte) (*report, error) {
	var r report
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, err
	}
	if len(r.Utilization) == 0 {
		return nil, errors.New("the report has no utilization")
	}
	return &r, nil
}

func (r *report) utilization() []Utilization {
	out := []Utilization{}
	for _, bel := range sortedKeys(r.Utilization) {
		u := r.Utilization[bel]
		out = append(out, Utilization{Bel: bel, Used: u.Used,
			Available: u.Available})
	}
	return out
}

// ps rounds to three decimals (a picosecond, a kilohertz): nextpnr
// prints single-precision values with the digits of a double.
func ps(x float64) float64 { return math.Round(x*1000) / 1000 }

func (r *report) clocks(l *locator) []Clock {
	out := []Clock{}
	for _, net := range sortedKeys(r.Fmax) {
		f := r.Fmax[net]
		c := Clock{Net: net, AchievedMHz: ps(f.Achieved),
			ConstraintMHz: ps(f.Constraint), Met: f.Achieved >= f.Constraint}
		if s, ok := l.signal(l.netlist.clockName(net)); ok {
			c.Signal = s.Name
		}
		out = append(out, c)
	}
	return out
}

func (r *report) paths(l *locator) []Path {
	out := []Path{}
	for _, p := range r.CriticalPaths {
		q := Path{From: p.From, To: p.To, Hops: []Hop{}}
		for i, h := range p.Path {
			hop := Hop{Type: h.Type, DelayNS: ps(h.Delay), From: h.From.pin(),
				To: h.To.pin(), Net: h.Net}
			q.DelayNS += h.Delay
			switch {
			case h.Type == "routing":
				l.locate(&hop, strings.Join(h.Sources, "|")+"|"+
					l.netlist.netSrc(h.Net), h.Net)
				hop.Object = l.netlist.netPath(h.Net)
			case h.Type == "clk-to-q" && i+1 < len(p.Path):
				// A register packed with a LUT has the LUT's name; the
				// net it drives leads to it.
				net := p.Path[i+1].Net
				l.locate(&hop, l.netlist.netSrc(net), net)
				hop.Object = l.netlist.netPath(net)
			default:
				l.locate(&hop, l.netlist.cellSrc(h.To.Cell), h.To.Cell)
				hop.Object = l.netlist.cellPath(h.To.Cell)
			}
			q.Hops = append(q.Hops, hop)
		}
		r.ends(l, &q)
		q.DelayNS = ps(q.DelayNS)
		out = append(out, q)
	}
	return out
}

// Signal is a signal or port of the design: Name is its path below the
// top as the netlist spells it, such as "u1.count", and Span its
// declaration.
type Signal struct {
	Name string
	Span Span
	// Path is the name below the top as GoHard spells it in messages
	// and in its own netlists, such as "lanes_g(1).u_lane.count".
	Path string
	// Port reports a port of an entity.
	Port bool
}

// locator finds the VHDL place of netlist names.
type locator struct {
	netlist *netlist
	inputs  map[string]bool
	signals map[string]Signal
	// names are the net names of each bit, sorted.
	names map[bit][]string
}

func newLocator(n *netlist, inputs []Input, signals []Signal) *locator {
	l := &locator{netlist: n, inputs: map[string]bool{},
		signals: map[string]Signal{}}
	for _, in := range inputs {
		l.inputs[in.Path] = true
	}
	for _, s := range signals {
		for _, name := range []string{s.Name, s.Path} {
			key := strings.ToLower(name)
			if _, ok := l.signals[key]; !ok && key != "" {
				l.signals[key] = s
			}
		}
	}
	l.names = map[bit][]string{}
	for _, name := range sortedKeys(n.nets) {
		if b := n.nets[name]; b != constant {
			l.names[b] = append(l.names[b], name)
		}
	}
	return l
}

// locate sets the spans of h from the src attribute, else from the
// signal name starts with.
func (l *locator) locate(h *Hop, src, name string) {
	s, ok := l.signal(name)
	if ok {
		h.Signal = s.path()
	}
	h.Spans = parseSrc(src, func(p string) bool { return l.inputs[p] })
	if len(h.Spans) > 0 {
		return
	}
	h.Spans = []Span{}
	if ok {
		h.Spans, h.Approximate = append(h.Spans, s.Span), true
	}
}

// signal finds the signal a net or cell is named after. The mapper
// appends to the name of the signal it works on
// ("count_SB_DFF_Q_3_D"), so the longest signal name that ends at a
// separator wins. nextpnr-ecp5 puts "$glbnet$" before a global clock.
func (l *locator) signal(name string) (Signal, bool) {
	low := strings.TrimPrefix(strings.ToLower(name), "$glbnet$")
	for end := len(low); end > 0; end-- {
		if end < len(low) && !strings.ContainsRune("_[.$", rune(low[end])) {
			continue
		}
		if s, ok := l.signals[low[:end]]; ok {
			return s, true
		}
	}
	return Signal{}, false
}

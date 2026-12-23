package reports

import (
	"regexp"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/impl"
)

// quartus reads the text reports of Quartus Prime.
type quartus struct{}

func (quartus) name() string { return "quartus" }

// quartusTables splits a report into its tables:
//
//	+-------+
//	; Title ;
//	+---+---+
//	; A ; B ;
//	+---+---+
//	; 1 ; 2 ;
//	+---+---+
//
// A table of two columns has no head; its rows are all in rows.
func quartusTables(text string) []table {
	var out []table
	var t *table
	section := 0 // lines "+--" seen in t
	var under strings.Builder
	end := func() {
		if t == nil {
			return
		}
		if section <= 3 && t.head != nil {
			t.rows = append([][]string{t.head}, t.rows...)
			t.head = nil
		}
		out = append(out, *t)
		t = nil
		under.Reset()
	}
	for line := range strings.Lines(text) {
		line = strings.TrimRight(line, "\r\n \t")
		switch {
		case strings.HasPrefix(line, "+-"):
			if t == nil {
				t, section = &table{under: under.String()}, 0
			}
			section++
		case strings.HasPrefix(line, ";") && t != nil:
			cells := strings.Split(strings.TrimSuffix(line[1:], ";"),
				";")
			switch {
			case section == 1:
				t.title = strings.TrimSpace(strings.Join(cells, ";"))
			case section == 2 && t.head == nil:
				for i := range cells {
					cells[i] = strings.TrimSpace(cells[i])
				}
				t.head = cells
			default:
				t.rows = append(t.rows, cells)
			}
		default:
			end()
			under.WriteString(line + "\n")
		}
	}
	end()
	return out
}

var (
	quartusSetup = regexp.MustCompile(`(?:^| )Setup: '(.+)'$`)
	quartusPath  = regexp.MustCompile(
		`(?m)^Path #\d+: ([A-Za-z]+) slack is (-?[0-9.]+)`)
	quartusMemory = regexp.MustCompile(`^M\d+Ks?$`)
)

func (v quartus) read(b *builder, data []byte) bool {
	known := false
	var open *path // the path of report_timing being read
	for _, t := range quartusTables(string(data)) {
		// The heading is after the table of the path before.
		if m := quartusPath.FindStringSubmatch(t.under); m != nil {
			open = nil
			if slack, ok := number(m[2]); ok && m[1] == "Setup" {
				open, known = &path{slack: slack}, true
			}
		}
		switch {
		case strings.HasSuffix(t.title, "Timing Analyzer Summary"),
			t.title == "Fitter Summary":
			known = true
			for _, r := range t.all() {
				v.summary(b, cell(r, 0), cell(r, 1))
			}
		case t.title == "Clocks":
			n, f := t.column("Clock Name"), t.column("Frequency")
			for _, r := range t.rows {
				if mhz, ok := frequency(cell(r, f)); ok && cell(r, n) != "" {
					b.clock(cell(r, n)).allowed = mhz
				}
			}
		case strings.HasSuffix(t.title, "Fmax Summary"):
			// One table for each model of the delays: the slowest
			// counts.
			n := t.column("Clock Name")
			f := t.column("Restricted Fmax", "Fmax")
			for _, r := range t.rows {
				mhz, ok := frequency(cell(r, f))
				if !ok || cell(r, n) == "" {
					continue
				}
				c := b.clock(cell(r, n))
				if c.achieved == 0 || mhz < c.achieved {
					c.achieved = mhz
				}
			}
		case quartusSetup.MatchString(t.title):
			b.paths = append(b.paths, v.setup(t)...)
		case t.title == "Path Summary" && open != nil:
			for _, r := range t.all() {
				switch x := cell(r, 1); cell(r, 0) {
				case "From Node":
					open.from = x
				case "To Node":
					open.to = x
				case "Launch Clock":
					open.fromClock = x
				case "Latch Clock":
					open.toClock = x
				}
			}
		case t.title == "Data Arrival Path" && open != nil:
			open.steps = v.arrival(t, *open)
			for _, s := range open.steps {
				open.delay += s.ns
			}
			if open.steps != nil && open.to != "" &&
				open.toClock != "" {
				b.paths = append(b.paths, *open)
			}
			open = nil
		case t.title == "Fitter Resource Utilization by Entity":
			known = true
			v.entities(b, t)
		}
	}
	return known
}

// all are the rows of a table of two columns, with the head if the
// table has one.
func (t table) all() [][]string {
	if t.head == nil {
		return t.rows
	}
	return append([][]string{t.head}, t.rows...)
}

func (quartus) summary(b *builder, name, value string) {
	switch name = strings.TrimSpace(name); name {
	case "Quartus Prime Version", "Quartus II Version",
		"Quartus II 64-Bit Version":
		b.version = strings.TrimPrefix(value, "Version ")
	case "Device", "Device Name":
		b.madeFor(value)
	case "Top-level Entity Name":
		if b.Top != "" && !strings.EqualFold(value, b.Top) {
			b.problem = "the entity " + value + ", not " + b.Top
		}
	case "Family", "Device Family":
		b.part.Family = value
	default:
		b.use(name, value)
	}
}

func (quartus) setup(t table) []path {
	slack, delay := t.column("Slack"), t.column("Data Delay")
	from, to := t.column("From Node"), t.column("To Node")
	launch, latch := t.column("Launch Clock"), t.column("Latch Clock")
	var out []path
	for _, r := range t.rows {
		s, ok := number(cell(r, slack))
		d, _ := number(cell(r, delay))
		if ok && cell(r, to) != "" && cell(r, latch) != "" {
			out = append(out, path{from: cell(r, from), to: cell(r, to),
				fromClock: cell(r, launch), toClock: cell(r, latch),
				slack: s, delay: d})
		}
	}
	return out
}

// arrival reads the steps of the data. They are below the row "data
// path", or, in a report without the clock path, all from the row of
// the register's own delay on.
func (quartus) arrival(t table, p path) []step {
	incr, kind := t.column("Incr"), t.column("Type")
	node := t.column("Element", "Node")
	name := func(r []string) string { return cell(r, node) }
	start := 0
	for i, r := range t.rows {
		if n := name(r); n == "data path" {
			start = i + 1
			break
		} else if n == "clock network delay" {
			start = i + 1
		}
	}
	var out []step
	for _, r := range t.rows[min(start, len(t.rows)):] {
		ns, ok := number(cell(r, incr))
		if !ok || name(r) == "" {
			continue
		}
		s := step{ns: ns, node: pin{cell: name(r)}}
		if n := s.node.cell; n != p.from && n != p.to {
			if before, after, ok := strings.CutLast(n, "|"); ok {
				s.node = pin{before, after}
			}
		}
		switch k := cell(r, kind); k {
		case "uTco":
			s.kind = "clk-to-q"
		case "IC", "RE":
			s.kind = "routing"
		case "iExt":
			s.kind = "source"
		default:
			s.kind = "logic"
		}
		out = append(out, s)
	}
	return out
}

// entities reads the cells of each instance. The columns differ from
// one device family to the next.
func (v quartus) entities(b *builder, t table) {
	name := t.column("Full Hierarchy Name")
	for _, r := range t.rows {
		full, ok := strings.CutPrefix(cell(r, name), "|")
		if !ok {
			continue
		}
		lut, ff, bram, dsp, lcs := 0, 0, 0, 0, 0
		for i, h := range t.head {
			n := count(cell(r, i))
			switch {
			case h == "Combinational ALUTs", h == "LUT-Only LCs",
				h == "LUT/Register LCs":
				lut += n
			case h == "Dedicated Logic Registers":
				ff = n
			case quartusMemory.MatchString(h):
				bram += n
			case h == "DSP Blocks", h == "DSP Elements":
				dsp = n
			case h == "Logic Cells":
				lcs = n
			}
		}
		var cells []impl.CellCount
		for _, c := range []impl.CellCount{{Type: "BRAM", Count: bram},
			{Type: "DSP", Count: dsp}, {Type: "FF", Count: ff},
			{Type: "LUT", Count: lut},
			{Type: "logic cells", Count: lcs}} {
			if c.Count > 0 {
				cells = append(cells, c)
			}
		}
		_, inst, below := strings.Cut(full, "|")
		if !below {
			b.cells = cells
			continue
		}
		b.below = append(b.below, impl.InstanceUse{
			Path: v.instance(strings.Split(inst, "|")), Cells: cells})
	}
}

// instance turns the parts of a hierarchical name into a path. A part
// is "entity:label", or just the label, and a label in a generate
// statement is "\name:index:label".
func (quartus) instance(parts []string) string {
	var out []string
	for _, p := range parts {
		entity, label, ok := strings.Cut(p, ":")
		if ok && !strings.HasPrefix(entity, `\`) {
			p = label
		}
		generate, inside := strings.CutPrefix(p, `\`)
		if !inside {
			out = append(out, p)
			continue
		}
		for x := range strings.SplitSeq(generate, ":") {
			if numberRE.FindString(x) == x && len(out) > 0 && x != "" {
				out[len(out)-1] += "(" + x + ")"
			} else {
				out = append(out, x)
			}
		}
	}
	return strings.Join(out, ".")
}

// quartusSuffix is what Quartus puts after the name of a register: the
// bit, "~reg0" and the like, the state of a state machine or the field
// of a record.
var quartusSuffix = regexp.MustCompile(`(~[^~]*|\[\d+\]|\.\w+)$`)

func (v quartus) path(cell string) []string {
	parts := strings.Split(cell, "|")
	n := len(parts) - 1
	leaf := parts[n]
	prefix := ""
	if n > 0 {
		prefix = v.instance(parts[:n]) + "."
	}
	return strip(prefix, leaf, quartusSuffix)
}

// strip is prefix with leaf, then with leaf less one suffix at a time.
func strip(prefix, leaf string, suffix *regexp.Regexp) []string {
	var out []string
	for leaf != "" && len(out) < 8 {
		out = append(out, prefix+leaf)
		loc := suffix.FindStringIndex(leaf)
		if loc == nil {
			break
		}
		leaf = leaf[:loc[0]]
	}
	return out
}

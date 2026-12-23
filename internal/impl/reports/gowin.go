package reports

import (
	"html"
	"regexp"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/impl"
)

// gowin reads the HTML reports of Gowin EDA.
type gowin struct{}

func (gowin) name() string { return "gowin" }

// htmlTables splits a page into its tables. The first row is the head
// if its cells are <th>, or if first and all are <td>, as the report of
// place and route writes them, when it has three or more. Nothing else
// of HTML matters here.
func htmlTables(page string) []table {
	var out []table
	var t *table
	var row []string
	heads := false // the row has <th>
	var text, under strings.Builder
	endRow := func() {
		if t == nil || row == nil {
			return
		}
		if t.head == nil && t.rows == nil && (heads || len(row) > 2) {
			t.head = row
		} else {
			t.rows = append(t.rows, row)
		}
		row, heads = nil, false
	}
	inCell := false
	endCell := func() {
		if inCell {
			row = append(row, strings.Join(strings.Fields(
				text.String()), " "))
		}
		inCell = false
		text.Reset()
	}
	for page != "" {
		before, rest, found := strings.Cut(page, "<")
		text.WriteString(html.UnescapeString(before))
		if !found {
			break
		}
		if after, ok := strings.CutPrefix(rest, "!--"); ok {
			_, page, _ = strings.Cut(after, "-->")
			continue
		}
		tag, after, _ := strings.Cut(rest, ">")
		page = after
		name, _, _ := strings.Cut(strings.ToLower(tag), " ")
		switch name = strings.TrimSpace(name); name {
		case "style", "script":
			_, page, _ = strings.Cut(page, "</"+name)
			_, page, _ = strings.Cut(page, ">")
		case "table":
			t = &table{under: under.String() + text.String()}
			row = nil
			text.Reset()
			under.Reset()
		case "/table":
			endCell()
			endRow()
			if t != nil {
				out = append(out, *t)
			}
			t = nil
		case "tr", "/tr":
			endCell()
			endRow()
		case "td", "th":
			endCell()
			inCell = true
			text.Reset()
			heads = heads || name == "th"
		case "/td", "/th":
			endCell()
		case "br", "br/", "p", "/p", "div", "/div", "li", "/li",
			"h1", "h2", "h3", "h4", "h5", "h6",
			"/h1", "/h2", "/h3", "/h4", "/h5", "/h6":
			if inCell {
				text.WriteByte(' ')
			} else if t == nil {
				under.WriteString(text.String() + "\n")
				text.Reset()
			}
		}
	}
	return out
}

// under says whether title is a line of its own above t, with or
// without a colon.
func (t table) named(title string) bool {
	for line := range strings.Lines(t.under) {
		if strings.TrimSuffix(strings.TrimSpace(line), ":") == title {
			return true
		}
	}
	return false
}

var gowinSection = regexp.MustCompile(
	`(?m)^\s*(Setup|Hold|Recovery|Removal) Analysis Report:?\s*$`)

func (v gowin) read(b *builder, data []byte) bool {
	known := false
	section := ""
	var open *path
	for _, t := range htmlTables(string(data)) {
		if m := gowinSection.FindAllStringSubmatch(t.under,
			-1); m != nil {
			section = m[len(m)-1][1]
		}
		switch {
		case t.column("Actual Fmax") >= 0:
			known = true
			n, fmax := t.column("Clock Name"), t.column("Actual Fmax")
			want, of := t.column("Constraint"), t.column("Entity")
			for _, r := range t.rows {
				if e := cell(r, of); e != "" && e != "TOP" {
					continue
				}
				got, ok1 := frequency(cell(r, fmax))
				need, ok2 := frequency(cell(r, want))
				if ok1 && ok2 && cell(r, n) != "" {
					c := b.clock(cell(r, n))
					if c.achieved == 0 || got < c.achieved {
						c.achieved, c.allowed = got, need
					}
				}
			}
		case t.column("Path Slack") >= 0:
			known = true
			if t.named("Setup Paths Table") {
				b.paths = append(b.paths, v.setup(t)...)
			}
		case t.named("Path Summary"):
			open = nil
			if section == "Setup" {
				open = v.pathSummary(t)
			}
		case t.named("Data Arrival Path") && open != nil:
			if open.steps = v.arrival(t); open.steps != nil {
				open.delay = 0
				for _, s := range open.steps {
					open.delay += s.ns
				}
				b.paths = append(b.paths, *open)
			}
			open = nil
		case t.named("Resource Usage Summary"):
			known = true
			v.resources(b, t)
		default:
			for _, r := range t.all() {
				switch name := cell(r, 0); {
				case name == "Part Number":
					b.madeFor(cell(r, 1))
					b.part.Family = "gowin"
				case name == "Device" && b.part.Name == "":
					b.part.Name, b.part.Device = cell(r, 1), cell(r, 1)
					b.part.Family = "gowin"
				case strings.HasSuffix(name, "Version") &&
					b.version == "" && len(r) == 2:
					b.version = cell(r, 1)
				}
			}
		}
	}
	return known
}

// event reads "clk:[R]", a clock and its edge.
func (gowin) event(s string) string {
	if c, ok := strings.CutSuffix(s, ":[R]"); ok {
		return "posedge " + c
	}
	if c, ok := strings.CutSuffix(s, ":[F]"); ok {
		return "negedge " + c
	}
	return s
}

func gowinPin(node string) pin {
	if before, after, ok := strings.CutLast(node, "/"); ok {
		return pin{before, after}
	}
	return pin{cell: node}
}

func (v gowin) setup(t table) []path {
	slack, delay := t.column("Path Slack"), t.column("Data Delay")
	from, to := t.column("From Node"), t.column("To Node")
	launch, latch := t.column("From Clock"), t.column("To Clock")
	var out []path
	for _, r := range t.rows {
		s, ok := number(cell(r, slack))
		d, _ := number(cell(r, delay))
		if ok && cell(r, to) != "" && cell(r, latch) != "" {
			out = append(out, path{from: gowinPin(cell(r, from)).cell,
				to: gowinPin(cell(r, to)).cell, slack: s, delay: d,
				fromClock: v.event(cell(r, launch)),
				toClock:   v.event(cell(r, latch))})
		}
	}
	return out
}

func (v gowin) pathSummary(t table) *path {
	var p path
	ok := false
	for _, r := range t.all() {
		x := cell(r, 1)
		switch cell(r, 0) {
		case "Slack":
			p.slack, ok = number(x)
		case "From":
			p.from = x
		case "To":
			p.to = x
		case "Launch Clk", "Launch Clock":
			p.fromClock = v.event(x)
		case "Latch Clk", "Latch Clock":
			p.toClock = v.event(x)
		}
	}
	if !ok || p.to == "" || p.toClock == "" {
		return nil
	}
	return &p
}

// arrival reads the steps from the register, or the input, on. The rows
// before are the path of the clock.
func (gowin) arrival(t table) []step {
	delay, kind := t.column("DELAY"), t.column("TYPE")
	node := t.column("NODE")
	var out []step
	for _, r := range t.rows {
		k := cell(r, kind)
		ns, ok := number(cell(r, delay))
		if out == nil && k != "tC2Q" && k != "tIn" || !ok {
			continue
		}
		s := step{kind: "logic", ns: ns, node: gowinPin(cell(r, node))}
		switch k {
		case "tC2Q":
			s.kind = "clk-to-q"
		case "tNET":
			s.kind = "routing"
		case "tIn":
			s.kind = "source"
		}
		out = append(out, s)
	}
	return out
}

var (
	gowinLUT = regexp.MustCompile(`(\d+) LUT\b`)
	gowinALU = regexp.MustCompile(`(\d+) ALU\b`)
)

// resources reads the use of the device; the rows that begin with "--"
// are parts of the one above them.
func (gowin) resources(b *builder, t table) {
	n := map[string]int{}
	above := ""
	for _, r := range t.rows {
		name, usage := cell(r, 0), cell(r, 1)
		part := strings.TrimLeft(name, "- ")
		if part == name {
			above = name
			b.use(name, usage)
		} else {
			b.use(above+": "+part, usage)
		}
		switch {
		case strings.HasPrefix(part, "LUT,ALU"):
			if m := gowinLUT.FindStringSubmatch(usage); m != nil {
				n["LUT"] = count(m[1])
			}
			if m := gowinALU.FindStringSubmatch(usage); m != nil {
				n["ALU"] = count(m[1])
			}
		case name == "Register":
			n["FF"] = count(usage)
		case name == "BSRAM":
			n["BRAM"] = count(usage)
		case name == "DSP":
			n["DSP"] = count(usage)
		}
	}
	b.cells = nil
	for _, k := range []string{"ALU", "BRAM", "DSP", "FF", "LUT"} {
		if n[k] > 0 {
			b.cells = append(b.cells, impl.CellCount{Type: k,
				Count: n[k]})
		}
	}
}

// gowinSuffix is what synthesis puts after the name of a register: the
// bit, and "_s0" or "_Z".
var gowinSuffix = regexp.MustCompile(`(_s\d+|_Z|_\d+|\[\d+\])$`)

var gowinIndex = strings.NewReplacer("[", "(", "]", ")")

func (gowin) path(cell string) []string {
	prefix := ""
	i := strings.LastIndexByte(cell, '/')
	if i >= 0 {
		prefix = gowinIndex.Replace(strings.ReplaceAll(cell[:i], "/",
			".")) + "."
	}
	return strip(prefix, cell[i+1:], gowinSuffix)
}

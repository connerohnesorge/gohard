package impl

import (
	"bytes"
	"cmp"
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/parts"
)

// Incremental runs (#89): place and route start from the build before.
// nextpnr has no option for that, but it runs Python before it places
// and before it routes. Those programs, lock_place.py and lock_route.py,
// bind each cell that has the name and type of a cell of the build
// before to the same place, but for the neighbours of new cells, then
// the wires between such cells.
// The programs ask nextpnr whether each place and wire is free, and it
// places and routes the rest around them; misrouted looks at the result
// once more. The function of the netlist is not touched: only the
// place of a cell comes from the old build, never what it does.

//go:embed lock_place.py
var lockPlace string

//go:embed lock_route.py
var lockRoute string

// MaxChanged is the part of the cells that an incremental run may place
// anew: the new ones and those next to them. With more, nothing is bound
// and the run is a full one: on tools/implbench's HX8K design, freeing
// 40 % took half the CPU time of a full run but lost 6 to 14 % fmax.
const MaxChanged = 0.3

// MaxLoss is how much slower than the last full build a clock may be
// after an incremental run; with more, a full one follows. New cells get
// what the kept ones left free: a new lane of tools/implbench's HX8K
// design is spread over the holes between 27 others, and new registers
// end up eight rows from the carry chains they feed.
const MaxLoss = 0.05

// Incremental says how much of the build before a build kept.
type Incremental struct {
	// Base is the placed_sha256 of the build before.
	Base string `json:"base"`
	// Full is why the run was a full one after all, or "".
	Full string `json:"full,omitempty"`
	// CellsKept of Cells are where they were, ArcsKept of Arcs (a net
	// and one of its sinks) use the same wires. Cells with a fixed
	// place are not counted as kept.
	CellsKept int `json:"cells_kept"`
	Cells     int `json:"cells"`
	ArcsKept  int `json:"arcs_kept"`
	Arcs      int `json:"arcs"`
}

// links are the output ports that a dedicated wire joins to an input of
// a neighbour, with those inputs: nextpnr places such cells together.
var links = map[parts.Family]map[string][]string{
	parts.ICE40: {"COUT": {"CIN", "I3"}, "LO": {"I2"}},
	// F1 joins the two LUTs of a LUT5, WDO and WADO a RAM.
	parts.ECP5: {"FCO": {"FCI"}, "F": {"DI", "F1", "FXA", "FXB"},
		"OFX": {"DI", "FXA", "FXB"}, "WDO0": {"WD"}, "WDO1": {"WD"},
		"WDO2": {"WD"}, "WDO3": {"WD"}, "WADO0": {"WAD0"},
		"WADO1": {"WAD1"}, "WADO2": {"WAD2"}, "WADO3": {"WAD3"}},
}

// base reads what an incremental run needs of the build before, prior to
// its removal; why says why there is none.
func (f *flow) base() (data []byte, inc *Incremental, why string) {
	if links[f.Part.Family] == nil {
		return nil, nil, "it needs an iCE40 or ECP5 part"
	}
	text, err := f.read(f.dir + "/" + RecordFile)
	if err != nil {
		return nil, nil, "there is no build before"
	}
	r, err := Unmarshal(text)
	if err != nil {
		return nil, nil, "the record of the build before cannot be read"
	}
	if r.Part != Describe(f.Part) {
		return nil, nil, "the build before is for " + r.Part.Name
	}
	if n := f.Frontend.Name(); r.Frontend != n {
		// The names of the cells of one mean nothing in the other.
		return nil, nil, "the build before is of the front end " +
			r.Frontend
	}
	if r.Seed != f.Seed {
		return nil, nil, "the build before has another seed"
	}
	placed, err := f.read(f.dir + "/placed.json")
	if err != nil || hash(Normalize(placed)) != r.PlacedSHA256 {
		return nil, nil, "placed.json is not that of the build before"
	}
	f.fullMHz = map[string]float64{}
	for _, c := range r.Clocks {
		f.fullMHz[c.Net] = cmp.Or(c.FullMHz, c.AchievedMHz)
	}
	data, err = lockData(placed, links[f.Part.Family])
	if err != nil {
		return nil, nil, "placed.json cannot be read: " +
			clip(err.Error())
	}
	return data, &Incremental{Base: r.PlacedSHA256}, ""
}

type pin struct{ cell, port string }

// lockData writes a placed netlist as the lines the programs read, with
// tabs between the fields:
//
//	c CELL TYPE BEL
//	l CELL PORT DRIVER PORT             a dedicated wire (links)
//	n NET DRIVER PORT SINKS ROUTE       SINKS is "CELL PORT ...",
//	                                    ROUTE nextpnr's ROUTING
//
// Names with white space, which only a few tools write, are left out.
func lockData(placed []byte, links map[string][]string) ([]byte, error) {
	n, err := parseNetlist(placed)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	line := func(fields ...string) {
		b.WriteString(strings.Join(fields, "\t"))
		b.WriteByte('\n')
	}
	odd := func(s string) bool { return strings.ContainsAny(s, " \t\r\n") }
	driver, sinks := map[bit]pin{}, map[bit][]pin{}
	for _, name := range sortedKeys(n.top.Cells) {
		c := n.top.Cells[name]
		bel, _ := c.Attributes["NEXTPNR_BEL"].(string)
		if bel == "" || odd(name) {
			continue
		}
		line("c", name, c.Type, bel)
		for _, port := range sortedKeys(c.Connections) {
			for _, x := range c.Connections[port] {
				if x == constant {
					continue
				}
				if c.Directions[port] == "output" {
					driver[x] = pin{name, port}
				} else {
					sinks[x] = append(sinks[x], pin{name, port})
				}
			}
		}
	}
	for _, name := range sortedKeys(n.top.Nets) {
		net := n.top.Nets[name]
		if len(net.Bits) != 1 || odd(name) {
			continue
		}
		x := net.Bits[0]
		d, ok := driver[x]
		if !ok || len(sinks[x]) == 0 {
			continue
		}
		var to []string
		for _, s := range sinks[x] {
			to = append(to, s.cell, s.port)
			if slices.Contains(links[d.port], s.port) {
				line("l", s.cell, s.port, d.cell, d.port)
			}
		}
		route, _ := net.Attributes["ROUTING"].(string)
		if route = strings.TrimSpace(route); route != "" && !odd(route) {
			line("n", name, d.cell, d.port, strings.Join(to, " "),
				route)
		}
	}
	return b.Bytes(), nil
}

// lock writes the programs and what they read, and returns the options
// of nextpnr that run them.
func (f *flow) lock(data []byte) ([]string, error) {
	name := f.dir + "/lock.txt"
	place, route := f.dir+"/lock_place.py", f.dir+"/lock_route.py"
	var head strings.Builder
	fmt.Fprintf(&head, "DATA = %s\nLIMIT = %g\nLINKS = {",
		strconv.QuoteToASCII(name), MaxChanged)
	m := links[f.Part.Family]
	for _, out := range sortedKeys(m) {
		fmt.Fprintf(&head, "%q: (\"%s\",), ", out,
			strings.Join(m[out], `", "`))
	}
	head.WriteString("}\n")
	for _, w := range []struct{ name, text string }{
		{name, string(data)}, {place, head.String() + lockPlace},
		{route, lockRoute},
	} {
		if err := f.write(w.name, []byte(w.text)); err != nil {
			return nil, err
		}
	}
	return []string{"--pre-place", place, "--pre-route", route}, nil
}

var (
	keptCells = regexp.MustCompile(
		`(?m)^gohard: kept (\d+) of (\d+) cells`)
	keptArcs = regexp.MustCompile(
		`(?m)^gohard: kept (\d+) of (\d+) arcs`)
)

// kept reads what the programs printed.
func (inc *Incremental) kept(out []byte) {
	get := func(re *regexp.Regexp, n, of *int) {
		if m := re.FindSubmatch(out); m != nil {
			*n, _ = strconv.Atoi(string(m[1]))
			*of, _ = strconv.Atoi(string(m[2]))
		}
	}
	get(keptCells, &inc.CellsKept, &inc.Cells)
	get(keptArcs, &inc.ArcsKept, &inc.Arcs)
	if inc.CellsKept == 0 {
		inc.Full = "too much of the netlist changed"
	}
}

// slower says which clock lost more than MaxLoss, "" if none did.
func (f *flow) slower() (string, error) {
	text, err := f.read(f.dir + "/report.json")
	if err != nil {
		return "", err
	}
	rep, err := parseReport(text)
	if err != nil {
		return "", nil //nolint:nilerr // finish reports it
	}
	for _, net := range sortedKeys(rep.Fmax) {
		now, was := rep.Fmax[net].Achieved, f.fullMHz[net]
		if now < was*(1-MaxLoss) {
			return fmt.Sprintf("%s would only reach %s MHz, after %s in "+
				"the last full build", net, mhz(now), mhz(was)), nil
		}
	}
	return "", nil
}

// lutPip is a pip through a LUT or to one of its inputs, as iCE40 and
// ECP5 name them: tile, LUT, the input and where it goes.
var lutPip = regexp.MustCompile(
	`^(X\d+/Y\d+)/(?:[\d.]*lutff_([0-7]):in_([0-3])(?:_lut)?\.->\.` +
		`[\d.]*lutff_[0-7]:(out|in_[0-3]_lut)|` +
		`0_0_([A-D])([0-7])->0_0_([A-D])[0-7]_SLICE)$`)

// misrouted looks for what the bound wires could break without nextpnr
// noticing, since it takes a bound wire as it is: a net through a LUT
// that a cell uses, and swapped inputs of a LUT that has a carry or is a
// memory, which only some swaps leave as it was. lock_route.py binds no
// such wire; the netlist would not show it, and for the ECP5 nothing
// decodes the bitstream.
func (f *flow) misrouted() (string, error) {
	placed, err := f.read(f.dir + "/placed.json")
	if err != nil {
		return "", err
	}
	n, err := parseNetlist(placed)
	if err != nil {
		return "", nil //nolint:nilerr // finish reports it
	}
	return n.misrouted(), nil
}

func (n *netlist) misrouted() string {
	at := map[string]jsonCell{}
	for _, name := range sortedKeys(n.top.Cells) {
		c := n.top.Cells[name]
		if bel, _ := c.Attributes["NEXTPNR_BEL"].(string); bel != "" {
			at[bel] = c
		}
	}
	for _, name := range sortedKeys(n.top.Nets) {
		route, _ := n.top.Nets[name].Attributes["ROUTING"].(string)
		for i, pip := range strings.Split(route, ";") {
			if i%3 != 1 || !strings.Contains(pip, "->") {
				continue
			}
			m := lutPip.FindStringSubmatch(pip)
			if m == nil {
				continue
			}
			bel, in, out := m[1]+"/lc"+m[2], m[3], m[4]
			if m[2] == "" {
				z := m[6][0] - '0'
				bel = fmt.Sprintf("%s/SLICE%c.K%d", m[1], 'A'+z/2, z%2)
				in, out = m[5], m[7]
			} else if out != "out" {
				out = out[3:4]
			}
			c, used := at[bel]
			if !used || in == out {
				continue
			}
			carry, _ := c.Parameters["CARRY_ENABLE"].(string)
			mode, _ := c.Parameters["MODE"].(string)
			switch pair := min(in, out) + max(in, out); {
			case out == "out":
				return "net " + name + " goes through the used LUT " + bel
			case strings.HasSuffix(carry, "1") && pair != "12",
				mode == "CCU2" && pair != "AB" && pair != "CD",
				mode != "" && mode != "LOGIC" && mode != "CCU2":
				return "net " + name + " is at another input of " + bel
			}
		}
	}
	return ""
}

// failure is the message of a failed step; ok is false when the step was
// interrupted or could not be started, which a full run cannot help.
func failure(err error) (msg string, ok bool) {
	var s stop
	if !errors.As(err, &s) || s.d.Code == diag.ImplTimeout {
		return "", false
	}
	return s.d.Message, true
}

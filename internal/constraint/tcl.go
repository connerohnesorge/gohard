package constraint

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/tcl"
)

// maxTclErrors bounds the unterminated words Parse recovers from, each
// of which may scan the rest of the file.
const maxTclErrors = 50

// sdcCommands are the SDC commands GoHard reads (#81): those that name
// ports through get_ports. The rest of the known commands are in
// tclVerbatim.
var sdcCommands = []string{"create_clock", "create_generated_clock",
	"set_clock_groups", "set_clock_latency", "set_clock_uncertainty",
	"set_drive", "set_driving_cell", "set_false_path",
	"set_input_delay", "set_input_transition", "set_load",
	"set_max_delay", "set_min_delay", "set_multicycle_path",
	"set_output_delay"}

// tclVerbatim are commands known to say nothing about a port's pin,
// buffer or clock; they pass through without a hint.
var tclVerbatim = []string{"current_design", "derive_clock_uncertainty",
	"derive_clocks", "derive_pll_clocks", "ldc_set_sysconfig",
	"set_global_assignment", "set_operating_conditions",
	"set_time_format", "set_units", "update_timing_netlist"}

// tcl reads the Tcl formats: it splits the script into commands and
// reads those the format declares. Nothing is evaluated.
func (f *File) tcl() {
	f.src = []byte(f.Text)
	defer func() { f.src = nil }()
	for from, errs := 0, 0; ; errs++ {
		cmds, serr := tcl.SplitRange(f.src, from, len(f.src))
		for _, c := range cmds {
			end := c.Words[len(c.Words)-1].End
			// SplitRange restarts after a syntax error, whose text is
			// already an item.
			f.tclCommand(c, Span{max(c.Off, f.end()), end})
		}
		if serr == nil {
			return
		}
		// Resume on the line after the word that never ends.
		eol := f.lineEnd(serr.Off)
		if errs == maxTclErrors {
			eol = len(f.Text)
		}
		at := Span{serr.Off, serr.Off + 1}
		f.problem(at, true, serr.Reason)
		start := strings.LastIndexByte(f.Text[:serr.Off], '\n') + 1
		f.item(Invalid, max(start, f.end()), eol)
		if eol == len(f.Text) {
			return
		}
		from = eol + 1
	}
}

// arg is one argument of a command: an option with its value, or a
// positional word.
type arg struct {
	opt string
	val tcl.Word
}

// tclArgs pairs the options of c with their values. flags take none.
func tclArgs(c tcl.Command, flags ...string) []arg {
	var out []arg
	for i := 1; i < len(c.Words); i++ {
		w := c.Words[i]
		if len(w.Text) > 1 && w.Text[0] == '-' && !w.Subst &&
			(w.Text[1] < '0' || w.Text[1] > '9') && w.Text[1] != '.' {
			if i+1 < len(c.Words) &&
				!slices.Contains(flags, w.Text) {
				i++
				out = append(out, arg{w.Text, c.Words[i]})
			} else {
				out = append(out, arg{opt: w.Text})
			}
			continue
		}
		out = append(out, arg{"", w})
	}
	return out
}

func (f *File) tclCommand(c tcl.Command, st Span) {
	head := c.Words[0].Text
	n := len(f.Constraints)
	known := true
	switch {
	case f.Format == QSF && head == "set_location_assignment",
		f.Format == QSF && head == "set_instance_assignment":
		f.qsfAssignment(c, st)
	case f.Format == XDC && head == "set_property":
		f.xdcProperty(c, st)
	case f.Format == PDC && (head == "ldc_set_location" ||
		head == "ldc_set_port" || head == "set_io"):
		f.pdcPort(c, st)
	case f.Format != QSF && slices.Contains(sdcCommands, head):
		f.sdcCommand(c, st)
	case slices.Contains(tclVerbatim, head):
	default:
		known = false
	}
	if !known && !(f.Format == QSF && strings.HasPrefix(head, "set_")) {
		f.Problems = append(f.Problems, Problem{Span: st, Tcl: true,
			Message: "GoHard does not read the Tcl command " +
				firstLine(head)})
	}
	if len(f.Constraints) > n {
		f.item(Statement, st.Start, st.End)
	} else {
		f.item(Verbatim, st.Start, st.End)
	}
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if len(s) > 40 {
		s = strings.ToValidUTF8(s[:40], "") + "..."
	}
	return s
}

// add appends one constraint for each port.
func (f *File) add(c Constraint, ports []Name) {
	// -quiet, on the command or on its get_ports, asks for no message.
	c.Quiet = len(ports) > 0 && strings.Contains(
		f.Text[c.Span.Start:c.Span.End], " -quiet")
	for _, p := range ports {
		c.Port = p
		c.Pattern = strings.ContainsAny(p.Text, "*?")
		f.Constraints = append(f.Constraints, c)
	}
}

// literal is a word's text as written, without quotes or braces; ok is
// false for a word that Tcl would substitute, except for the [n] and
// [*] of a bus bit, which the tools take as they stand.
func (f *File) literal(w tcl.Word) (Name, bool) {
	n := f.name(w.Off, w.End)
	if t := n.Text; len(t) >= 2 && (t[0] == '{' && t[len(t)-1] == '}' ||
		t[0] == '"' && t[len(t)-1] == '"') {
		n = f.name(w.Off+1, w.End-1)
		if t[0] == '{' {
			// {\a-b\ } is how Tcl writes a name that ends in a
			// backslash.
			for n.Text != "" && isBlank(n.Text[0]) {
				n = f.name(n.Start+1, n.End)
			}
			for n.Text != "" && isBlank(n.Text[len(n.Text)-1]) {
				n = f.name(n.Start, n.End-1)
			}
			return n, n.Text != ""
		}
	}
	if strings.ContainsRune(n.Text, '$') || n.Text == "" {
		return n, false
	}
	for rest := n.Text; ; { // arr[1][0] has two
		i := strings.IndexByte(rest, '[')
		if i < 0 {
			return n, true
		}
		j := strings.IndexByte(rest[i:], ']')
		if n.Text[0] == '[' || j < 2 || strings.Trim(rest[i+1:i+j],
			"0123456789*:") != "" {
			return n, false
		}
		rest = rest[i+j+1:]
	}
}

// listWords splits the text of a Tcl list; the backslash of a
// continued line is white space.
func (f *File) listWords(n Name) []Name {
	return slices.DeleteFunc(f.words(n.Start, n.End), func(w Name) bool {
		return w.Text == `\` && w.End < len(f.Text) &&
			(f.Text[w.End] == '\n' || f.Text[w.End] == '\r')
	})
}

// objects returns the names that word w refers to: the arguments of a
// [get_ports ...] (or get_nets, or list), or a plain word when bare.
func (f *File) objects(w tcl.Word, bare bool) (ports, nets []Name) {
	return f.objectsIn(w, bare, 0)
}

func (f *File) objectsIn(w tcl.Word, bare bool, depth int) (ports,
	nets []Name,
) {
	if n, ok := f.literal(w); ok {
		if bare {
			ports = f.listWords(n)
		}
		return ports, nil
	}
	if depth > 8 || w.End-w.Off < 2 || f.Text[w.Off] != '[' ||
		f.Text[w.End-1] != ']' {
		return nil, nil
	}
	cmds, serr := tcl.SplitRange(f.src, w.Off+1, w.End-1)
	if serr != nil || len(cmds) != 1 {
		return nil, nil
	}
	c := cmds[0]
	head := c.Words[0].Text
	switch head {
	case "get_ports", "get_nets", "list", "get_nodes":
	default:
		return nil, nil
	}
	args := tclArgs(c, "-quiet", "-nowarn", "-nocase", "-regexp",
		"-hierarchical", "-compatibility_mode", "-no_duplicates")
	if slices.ContainsFunc(args, func(a arg) bool {
		return a.opt == "-regexp" || a.opt == "-nocase"
	}) {
		return nil, nil // not a name as GoHard matches it
	}
	for _, a := range args {
		if a.opt != "" {
			continue
		}
		ps, ns := f.objectsIn(a.val, head != "list" || bare, depth+1)
		if head == "get_nets" || head == "get_nodes" {
			nets = append(nets, ps...)
			ps = nil
		}
		ports, nets = append(ports, ps...), append(nets, ns...)
	}
	return ports, nets
}

func (f *File) sdcCommand(c tcl.Command, st Span) {
	head := c.Words[0].Text
	out := Constraint{Kind: Timing, Span: st}
	args := tclArgs(c, "-add", "-add_delay", "-clock_fall", "-fall",
		"-hold", "-invert", "-max", "-min", "-rise", "-setup",
		"-asynchronous", "-exclusive", "-physically_exclusive",
		"-logically_exclusive", "-source_latency_included",
		"-network_latency_included", "-end", "-start",
		"-datapath_only")
	clock := head == "create_clock"
	if clock {
		out.Kind = Clock
	}
	for _, a := range args {
		n, ok := f.literal(a.val)
		if a.val.End == 0 || !ok {
			continue
		}
		switch a.opt {
		case "-period":
			if ns, _, ok := period(n.Text); ok {
				out.MHz = 1000 / ns
			} else if clock {
				f.problem(n.Span, true, n.Text+" is not a period "+
					"in nanoseconds")
			}
		case "-name":
			out.ClockName = n.Text
		}
	}
	for _, a := range args {
		if a.val.End == 0 || a.opt == "-name" || a.opt == "-clock" ||
			a.opt == "-group" {
			continue
		}
		o := out
		if a.opt != "" {
			o.Kind = Timing // the -source of a clock, for example
		}
		// A bare target names a port in no portable way.
		ports, nets := f.objects(a.val, false)
		f.add(o, ports)
		o.Net = true
		f.add(o, nets)
	}
}

func (f *File) qsfAssignment(c tcl.Command, st Span) {
	var to, name, value []Name
	for _, a := range tclArgs(c, "-disable", "-fall", "-remove",
		"-rise") {
		switch a.opt {
		case "-disable", "-remove":
			return
		case "-to", "-name", "":
			n, ok := f.literal(a.val)
			if !ok {
				if a.opt == "-to" {
					return // built from a variable
				}
				continue
			}
			switch a.opt {
			case "-to":
				to = append(to, n)
			case "-name":
				name = append(name, n)
			default:
				value = append(value, n)
			}
		}
	}
	if len(to) == 0 || len(value) == 0 {
		return
	}
	if t := to[0].Text; strings.HasPrefix(t, "~") ||
		strings.HasSuffix(t, "(n)") {
		return // a pin Quartus reserves, or the other half of a pair
	}
	out := Constraint{Kind: IO, Span: st}
	for _, n := range to {
		// a|b|c is a node inside the design.
		out.Net = out.Net || strings.Contains(n.Text, "|")
	}
	if c.Words[0].Text == "set_location_assignment" {
		pin := value[0]
		if !strings.HasPrefix(strings.ToUpper(pin.Text), "PIN_") {
			return // LAB_X1_Y2, IOBANK_3
		}
		out.Kind = Location
		out.Pins = []Name{f.name(pin.Start+4, pin.End)}
	} else {
		if len(name) == 0 {
			return
		}
		out.Attrs = []Attr{{name[0], value[0]}}
	}
	f.add(out, to)
}

func (f *File) xdcProperty(c tcl.Command, st Span) {
	var pos []tcl.Word
	var attrs []Attr
	for _, a := range tclArgs(c, "-quiet", "-verbose") {
		switch a.opt {
		case "":
			pos = append(pos, a.val)
		case "-dict":
			n, ok := f.literal(a.val)
			if !ok {
				return
			}
			ws := f.listWords(n)
			for i := 0; i+1 < len(ws); i += 2 {
				attrs = append(attrs, Attr{ws[i], ws[i+1]})
			}
		}
	}
	if attrs == nil && len(pos) >= 3 {
		name, ok1 := f.literal(pos[0])
		value, ok2 := f.literal(pos[1])
		if !ok1 || !ok2 {
			return
		}
		attrs = []Attr{{name, value}}
	}
	if len(pos) == 0 {
		return
	}
	ports, _ := f.objects(pos[len(pos)-1], false)
	loc := Constraint{Kind: Location, Span: st}
	io := Constraint{Kind: IO, Span: st}
	for _, a := range attrs {
		switch strings.ToUpper(a.Name.Text) {
		case "PACKAGE_PIN", "LOC":
			loc.Pins = append(loc.Pins, a.Value)
		default:
			io.Attrs = append(io.Attrs, a)
		}
	}
	if len(loc.Pins) > 0 {
		f.add(loc, ports)
	}
	if len(io.Attrs) > 0 {
		f.add(io, ports)
	}
}

// pdcPort reads ldc_set_location -site {A1} [get_ports p] and
// ldc_set_port -iobuf {K=V ...} [get_ports p] of Radiant, and Libero's
// set_io p -pinname A1 -io_std LVCMOS33.
func (f *File) pdcPort(c tcl.Command, st Span) {
	loc := Constraint{Kind: Location, Span: st}
	io := Constraint{Kind: IO, Span: st}
	var ports []Name
	for _, a := range tclArgs(c, "-register") {
		if a.val.End == 0 {
			continue
		}
		n, ok := f.literal(a.val)
		switch strings.ToLower(a.opt) {
		case "", "-port_name":
			ps, _ := f.objects(a.val, c.Words[0].Text == "set_io")
			ports = append(ports, ps...)
		case "-site", "-pinname", "-pin_name":
			if ok {
				loc.Pins = append(loc.Pins, f.listWords(n)...)
			}
		case "-iobuf":
			for _, w := range f.listWords(n) {
				if at, ok := f.attr(w); ok {
					io.Attrs = append(io.Attrs, at)
				}
			}
		default:
			if ok {
				opt := f.name(n.Start, n.Start)
				opt.Text = a.opt
				io.Attrs = append(io.Attrs, Attr{opt, n})
			}
		}
	}
	if len(loc.Pins) > 0 {
		f.add(loc, ports)
	}
	if len(io.Attrs) > 0 {
		f.add(io, ports)
	}
}

// period reads the period of a clock in nanoseconds. Quartus also takes
// a time or a frequency with a unit, "40.000 ns" or "50 MHZ"; other is
// the unit when it is not nanoseconds.
func period(s string) (ns float64, other string, ok bool) {
	i := len(s)
	for i > 0 && (s[i-1] >= 'a' && s[i-1] <= 'z' ||
		s[i-1] >= 'A' && s[i-1] <= 'Z') {
		i--
	}
	v, ok := frequency(strings.TrimSpace(s[:i]))
	if !ok {
		return 0, "", false
	}
	switch unit := strings.ToLower(s[i:]); unit {
	case "", "ns":
		return v, "", true
	case "ps":
		return v / 1000, s[i:], true
	case "us":
		return v * 1000, s[i:], true
	case "ms":
		return v * 1e6, s[i:], true
	case "khz":
		return 1e6 / v, s[i:], true
	case "mhz":
		return 1000 / v, s[i:], true
	case "ghz":
		return 1 / v, s[i:], true
	}
	return 0, "", false
}

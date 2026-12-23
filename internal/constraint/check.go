package constraint

import (
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/parts"
)

// Input is one target to check.
type Input struct {
	// Target is the target's name, for messages.
	Target string
	Files  []*File
	// Incomplete reports that a file of the target could not be read,
	// so a port without a pin may have it there.
	Incomplete bool
	// Top is the top entity, nil when it is not known; then only
	// syntax and pins are checked.
	Top *Top
	// Part is the zero Part when none is given.
	Part parts.Part
	// AllowUnconstrained is for a build that lets the tool place the
	// ports without a pin, which are then no error.
	AllowUnconstrained bool
	// NotClock reports that the design never uses the port as a
	// clock; nil checks no clocks.
	NotClock func(port int) bool
}

// Native is the constraint format that carries the pins of the
// family's open flow, or FormatNone.
func Native(f parts.Family) Format {
	switch f {
	case parts.ICE40:
		return PCF
	case parts.ECP5:
		return LPF
	case parts.Gowin:
		return CST
	}
	return FormatNone
}

// Check returns the constraint/ diagnostics of a target (#82), sorted.
// The severities follow what nextpnr 0.11.1 does with the same files:
// what it refuses is an error, what it skips a warning.
func Check(in Input) []diag.Diagnostic {
	c := &checker{in: in, native: Native(in.Part.Family)}
	for _, f := range in.Files {
		c.problems(f)
		if in.Top != nil {
			c.top = in.Top.For(f.Format, in.Part.Family)
		}
		for i := range f.Constraints {
			c.constraint(f, &f.Constraints[i])
		}
	}
	c.pins()
	c.unconstrained()
	return diag.Normalize(c.out)
}

// use is one constraint of a file.
type use struct {
	f   *File
	c   *Constraint
	top *Top // with the names of f
}

// netKey is one net of the top: a port and a bit (0 for a scalar).
type netKey struct{ port, bit int }

type checker struct {
	in     Input
	native Format
	// top is in.Top with the names of the file being checked.
	top *Top
	out []diag.Diagnostic
	// located are the location constraints of each net, in order of
	// the files; order is the nets as they first appear.
	located map[netKey][]use
	order   []netKey
	// exact are the names that location constraints use, once needed.
	exact map[string]bool
	// near are the nets a constraint names in another letter case or
	// form, already reported.
	near map[netKey]bool
	// unchecked are the ports (Port.Ident) of which a constraint places a part that
	// GoHard cannot name.
	unchecked map[string]bool
	// placed reports that some file places a port.
	placed bool
}

// Diagnostic returns a diagnostic at a span of the file.
func (f *File) Diagnostic(s Span, code diag.Code, args ...string,
) diag.Diagnostic {
	line, col := f.Position(s.Start)
	endLine, endCol := f.Position(s.End)
	return diag.New(code, args...).At(f.Path, line, col).To(endLine,
		endCol)
}

func (f *File) related(s Span, msg string) diag.Related {
	line, col := f.Position(s.Start)
	endLine, endCol := f.Position(s.End)
	return diag.Related{Path: f.Path, Line: line, Col: col,
		EndLine: endLine, EndCol: endCol, Message: msg}
}

func (c *checker) report(d diag.Diagnostic) { c.out = append(c.out, d) }

func (c *checker) problems(f *File) {
	// A family with a native format is built with nextpnr.
	nextpnr := f.Format == SDC && c.native != FormatNone
	if nextpnr {
		f.nextpnrSDC(func(at Span, msg string) {
			c.report(f.Diagnostic(at, diag.ConstraintSyntax,
				f.Format.String(), f.bom(at, msg)))
		}, func(at Span, msg string) {
			c.report(f.Diagnostic(at, diag.ConstraintIgnored,
				f.bom(at, msg)))
		})
	}
	for _, p := range f.Problems {
		if p.Tcl && nextpnr {
			continue // refused above
		}
		if p.Refused {
			c.report(f.Diagnostic(p.Span, diag.ConstraintSyntax,
				f.Format.String(), p.Message))
			continue
		}
		d := f.Diagnostic(p.Span, diag.ConstraintIgnored, p.Message)
		if p.Tcl {
			d.Severity = diag.Hint
		}
		c.report(d)
	}
}

func (c *checker) constraint(f *File, k *Constraint) {
	nets, known := c.nets(f, k)
	if k.Kind == Location && !k.Dropped {
		c.placed = true
		for _, n := range nets {
			if c.located == nil {
				c.located = map[netKey][]use{}
			}
			if c.located[n] == nil {
				c.order = append(c.order, n)
			}
			c.located[n] = append(c.located[n], use{f, k, c.top})
		}
	}
	// nextpnr looks at the pin only when it knows the port.
	if known && k.Kind == Location {
		c.checkPins(f, k)
	}
	if known && f.Format == c.native {
		c.attrs(f, k)
	}
	if k.Kind == Clock && len(nets) > 0 && c.in.NotClock != nil &&
		c.in.NotClock(nets[0].port) {
		c.report(f.Diagnostic(k.Port.Span,
			diag.ConstraintClockNotClock, k.Port.Text,
			c.in.Top.Name))
	}
}

// nets checks the port name of k and returns the nets it selects;
// known is false when the tool would find no port of that name.
func (c *checker) nets(f *File, k *Constraint) (out []netKey,
	known bool,
) {
	top := c.top
	if top == nil {
		return nil, true
	}
	name := k.Port.Text
	if k.Pattern {
		for i, p := range top.Ports {
			for bit, n := range p.Nets() {
				if glob(name, n) || glob(name, p.Name()) {
					out = append(out, netKey{i, bit})
				}
			}
			lit := name[:strings.IndexAny(name, "*?")]
			known = known || p.Shape == Unknown && (strings.HasPrefix(
				lit, p.Name()) || strings.HasPrefix(
				p.Name(), lit))
		}
		if len(out) > 0 || known || k.Net {
			return out, true
		}
	}
	m := top.Lookup(name)
	report := func(code diag.Code, args ...string) {
		d := f.Diagnostic(k.Port.Span, code, args...)
		if k.Quiet {
			d.Severity = diag.Hint
		}
		if m.Port >= 0 {
			d = d.WithRelated(top.Ports[m.Port].related())
		}
		c.report(d)
	}
	switch m.Status {
	case Found:
		return []netKey{{m.Port, max(m.Bit, 0)}}, true
	case Unchecked:
		if k.Kind == Location && !k.Dropped {
			if c.unchecked == nil {
				c.unchecked = map[string]bool{}
			}
			c.unchecked[top.Ports[m.Port].Ident] = true
		}
		return nil, true
	case Whole:
		p := top.Ports[m.Port]
		if p.Name() == name && (f.Format.Tcl() || k.Net) {
			for bit := range p.Width {
				out = append(out, netKey{m.Port, bit})
			}
			return out, true
		}
		if k.Net {
			return nil, true
		}
		report(diag.ConstraintIndexOutOfRange, name,
			"is a vector of "+strconv.Itoa(p.Width)+" bits; name "+
				"one, such as "+p.Net(0))
	case NotVector:
		if m.Bit == 0 && f.Format != PCF && f.Format != CST &&
			top.Ports[m.Port].Name() == name[:m.Base] {
			// nextpnr-ecp5 reads x[0] as x when x is one bit.
			return []netKey{{m.Port, 0}}, true
		}
		if k.Net {
			return nil, true
		}
		report(diag.ConstraintIndexOutOfRange, name,
			"has an index, but "+name[:m.Base]+" is one bit")
	case BadIndex:
		if k.Net {
			return nil, true
		}
		p := top.Ports[m.Port]
		report(diag.ConstraintIndexOutOfRange, name, "is outside "+
			p.Net(p.Width-1)+" to "+p.Net(0)+", the bits of the port")
	case WrongCase:
		n := netKey{m.Port, max(m.Bit, 0)}
		if k.Net {
			return nil, true
		}
		want := top.Ports[m.Port].Net(n.bit)
		d := f.Diagnostic(k.Port.Span, diag.ConstraintPortCase, name,
			want).WithRelated(top.Ports[m.Port].related())
		if k.Kind != Location || f.Format != c.native ||
			c.located[n] != nil || c.in.AllowUnconstrained ||
			c.laterExact(want) {
			d.Severity = diag.Warning
		}
		if k.Quiet {
			d.Severity = diag.Hint
		}
		c.report(d)
		if d.Severity == diag.Error {
			if c.near == nil {
				c.near = map[netKey]bool{}
			}
			c.near[n] = true
		}
	case NoPort:
		if k.Net {
			return nil, true
		}
		hint := ""
		if s := top.Suggest(name); s != "" {
			hint = "; did you mean " + s + "?"
		}
		report(diag.ConstraintUnknownPort, top.Name, name, hint)
	}
	return nil, false
}

// laterExact reports that some file places net by its exact name.
func (c *checker) laterExact(net string) bool {
	if c.exact == nil {
		c.exact = map[string]bool{}
		for _, f := range c.in.Files {
			for _, k := range f.Constraints {
				if k.Kind == Location && !k.Dropped {
					c.exact[k.Port.Text] = true
				}
			}
		}
	}
	return c.exact[net]
}

func (p Port) related() diag.Related {
	return diag.Related{Path: p.Path, Line: p.Line, Col: p.Col,
		EndLine: p.Line, EndCol: p.EndCol,
		Message: "port " + p.Ident + " is declared here"}
}

// checkPins reports the pins the package does not have.
func (c *checker) checkPins(f *File, k *Constraint) {
	if !c.in.Part.HasPins() || f.Format != c.native {
		return
	}
	for _, p := range k.Pins {
		if _, ok := c.in.Part.Pin(p.Text); !ok {
			c.report(f.Diagnostic(p.Span, diag.ConstraintUnknownPin,
				c.in.Part.Name, p.Text))
		}
	}
}

// attrs checks the values of I/O attributes.
func (c *checker) attrs(f *File, k *Constraint) {
	part := c.in.Part
	for _, a := range k.Attrs {
		if f.Format == PCF {
			if a.Name.Text == "-pullup_resistor" &&
				!strings.HasPrefix(part.Device, "up") {
				c.report(f.Diagnostic(a.Name.Span,
					diag.ConstraintBadIOStandard, a.Name.Text,
					"only the iCE40 UltraPlus parts have it"))
			}
			continue
		}
		name, value := a.Name.Text, a.Value.Text
		vs := part.Family.IOValues(name)
		if vs == nil {
			if f.Format == LPF && !slices.Contains(lpfIOBUF, name) {
				c.report(f.Diagnostic(a.Name.Span,
					diag.ConstraintIgnored, "nextpnr-ecp5 knows no "+
						"IOBUF attribute "+name))
			}
			continue
		}
		if part.Family == parts.Gowin {
			value = strings.ToUpper(value) // as gowin_pack reads it
		}
		if !slices.Contains(vs, value) {
			why := "it is none of the I/O standards of the family"
			if len(vs) < 10 {
				why = "it is " + list(vs)
			}
			c.report(f.Diagnostic(a.Value.Span,
				diag.ConstraintBadIOStandard, name+"="+a.Value.Text,
				why))
		}
	}
}

// lpfIOBUF are IOBUF attributes nextpnr-ecp5 takes without a list of
// values here.
var lpfIOBUF = []string{"BANK_VCC", "DIFFDRIVE", "VREF"}

// pins reports the ports that share a pin and the ports placed twice.
func (c *checker) pins() {
	type owner struct {
		net netKey
		use use
	}
	owners := map[string]owner{}
	for _, n := range c.order {
		us := c.located[n]
		last := us[len(us)-1]
		for i, u := range us[1:] {
			first := us[i]
			d := u.f.Diagnostic(u.c.Port.Span,
				diag.ConstraintDuplicatePort,
				u.top.Ports[n.port].Net(n.bit)).WithRelated(
				first.f.related(first.c.Span, "placed here first"))
			if u.f.Format != PCF {
				d.Severity = diag.Warning // the last one wins
			}
			c.report(d)
		}
		if last.f.Format == PCF {
			last = us[0]
		}
		if last.f.Format.Tcl() && len(last.c.Pins) != 1 {
			continue
		}
		for _, p := range last.c.Pins {
			key := p.Text
			if q, ok := c.in.Part.Pin(key); ok {
				key = q.Name // a pad named by its position
			}
			if last.f.Format.Tcl() {
				key = strings.ToUpper(key)
			}
			o, taken := owners[key]
			if !taken {
				owners[key] = owner{n, last}
				continue
			}
			if o.net == n {
				continue
			}
			c.report(last.f.Diagnostic(p.Span,
				diag.ConstraintDuplicatePin, p.Text,
				last.top.Ports[n.port].Net(n.bit),
				last.top.Ports[o.net.port].Net(o.net.bit)).WithRelated(
				o.use.f.related(o.use.c.Span, "the other port is "+
					"placed here")))
		}
	}
}

// unconstrained reports the ports with bits no file places, when a
// file places some port or the target has a pin file of its family.
func (c *checker) unconstrained() {
	native := slices.ContainsFunc(c.in.Files, func(f *File) bool {
		return c.native != FormatNone && f.Format == c.native
	})
	if c.in.Top == nil || c.in.Incomplete || c.in.AllowUnconstrained ||
		!native && !c.placed {
		return
	}
	top := c.in.Top
	if !native {
		for _, f := range c.in.Files {
			if VendorNames(f.Format, c.in.Part.Family) {
				top = top.For(f.Format, c.in.Part.Family)
			}
		}
	}
	for i, p := range top.Ports {
		if c.unchecked[p.Ident] {
			continue
		}
		var free []int
		for bit := range p.Nets() {
			n := netKey{i, bit}
			if c.located[n] == nil && !c.near[n] {
				free = append(free, int(p.index(bit)))
			}
		}
		slices.Sort(free)
		if len(free) == 0 {
			continue
		}
		name := p.Name()
		if len(free) < p.Width {
			name += "[" + ranges(free) + "]"
		}
		d := diag.New(diag.ConstraintUnconstrainedPort, name,
			c.in.Target).At(p.Path, p.Line, p.Col).To(p.Line, p.EndCol)
		if !native {
			d.Severity = diag.Warning // Quartus and others place it
		}
		c.report(d)
	}
}

// ranges writes sorted bit numbers as "7:4,0".
func ranges(bits []int) string {
	var out []string
	for i := len(bits) - 1; i >= 0; {
		j := i
		for j > 0 && bits[j-1] == bits[j]-1 {
			j--
		}
		s := strconv.Itoa(bits[i])
		if j < i {
			s += ":" + strconv.Itoa(bits[j])
		}
		out = append(out, s)
		i = j - 1
	}
	return strings.Join(out, ",")
}

// glob matches a Tcl pattern with * and ?; brackets are literal, as in
// a bus index.
func glob(pattern, name string) bool {
	esc := strings.NewReplacer("[", `\[`, "]", `\]`, `\`, `\\`, "/",
		"|")
	ok, err := path.Match(esc.Replace(pattern),
		strings.ReplaceAll(name, "/", "|"))
	return err == nil && ok
}

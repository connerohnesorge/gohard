package constraint

import (
	"slices"
	"strings"
)

// lpfSilent are Diamond preferences that neither place a port nor time
// a clock; nextpnr-ecp5 skips them, and that needs no word.
var lpfSilent = []string{"BANK", "BLOCK", "COMMERCIAL", "INDUSTRIAL",
	"SYSCONFIG", "TEMPERATURE", "VOLTAGE"}

// lpfSysconfig are the SYSCONFIG keys nextpnr-ecp5 0.11.1 takes; it
// refuses any other.
var lpfSysconfig = []string{"BACKGROUND_RECONFIG", "CONFIG_IOVOLTAGE",
	"CONFIG_MODE", "CONFIG_SECURE", "COMPRESS_CONFIG",
	"DONE_EX", "DONE_OD", "DONE_PULL", "INBUF", "MASTER_SPI_PORT",
	"MCCLK_FREQ", "SLAVE_PARALLEL_PORT", "SLAVE_SPI_PORT", "TRANSFR",
	"WAKE_UP"}

// lpf reads the LPF of nextpnr-ecp5 and Diamond: statements that end
// with ';' and may span lines, with # and // comments, of words
// separated by white space.
func (f *File) lpf() {
	var ws []Name // of the statement being read
	start := -1
	for i := 0; i < len(f.Text); {
		c := f.Text[i]
		switch {
		case c == '#', c == '/' && strings.HasPrefix(f.Text[i:], "//"):
			i = f.lineEnd(i)
		case c == ';':
			if start < 0 {
				start = i
			}
			f.lpfCommand(ws, Span{start, i + 1})
			ws, start = nil, -1
			i++
		case isBlank(c):
			i++
		default:
			j := i
			for j < len(f.Text) && !isBlank(f.Text[j]) &&
				f.Text[j] != ';' && f.Text[j] != '#' &&
				!strings.HasPrefix(f.Text[j:], "//") {
				j++
			}
			if start < 0 {
				start = i
			}
			ws = append(ws, f.name(i, j))
			i = j
		}
	}
	if len(ws) > 0 {
		st := Span{start, ws[len(ws)-1].End}
		f.problem(st, true, "expected ; at the end of the statement")
		f.item(Invalid, st.Start, st.End)
	}
}

// unquote removes the double quotes of an LPF word.
func (f *File) unquote(n Name) (Name, bool) {
	if !strings.HasPrefix(n.Text, `"`) {
		return n, n.Text != ""
	}
	if len(n.Text) < 3 || !strings.HasSuffix(n.Text, `"`) {
		return n, false
	}
	return f.name(n.Start+1, n.End-1), true
}

func (f *File) lpfCommand(ws []Name, st Span) {
	if len(ws) == 0 {
		f.item(Trivia, st.Start, st.End)
		return
	}
	bad := func(at Span, msg string) {
		f.problem(at, true, msg)
		f.item(Invalid, st.Start, st.End)
	}
	word := func(i int) string {
		if i < len(ws) {
			return ws[i].Text
		}
		return ""
	}
	ignored := func() {
		f.problem(st, false, "nextpnr-ecp5 ignores "+head(ws))
		f.item(Verbatim, st.Start, st.End)
	}
	switch ws[0].Text {
	case "LOCATE":
		if len(ws) != 5 || word(1) != "COMP" || word(3) != "SITE" {
			bad(st, `expected LOCATE COMP "PORT" SITE "PIN";`)
			return
		}
		port, ok1 := f.unquote(ws[2])
		pin, ok2 := f.unquote(ws[4])
		if !ok1 || !ok2 {
			bad(st, "a quoted name has no closing quote")
			return
		}
		f.Constraints = append(f.Constraints, Constraint{
			Kind: Location, Span: st, Port: port, Pins: []Name{pin}})
	case "IOBUF":
		if word(1) != "PORT" || len(ws) < 3 {
			bad(st, `expected IOBUF PORT "PORT" ATTR=VALUE...;`)
			return
		}
		port, ok := f.unquote(ws[2])
		if !ok {
			bad(ws[2].Span, "a quoted name has no closing quote")
			return
		}
		c := Constraint{Kind: IO, Span: st, Port: port}
		for _, w := range ws[3:] {
			a, ok := f.attr(w)
			if !ok {
				bad(w.Span, "expected ATTR=VALUE, not "+w.Text)
				return
			}
			c.Attrs = append(c.Attrs, a)
		}
		f.Constraints = append(f.Constraints, c)
	case "FREQUENCY":
		if w := word(1); w != "PORT" && w != "NET" {
			ignored()
			return
		}
		if len(ws) < 5 {
			bad(st, "expected FREQUENCY "+word(1)+
				` "NAME" NUMBER MHZ;`)
			return
		}
		name, ok := f.unquote(ws[2])
		if !ok {
			bad(ws[2].Span, "a quoted name has no closing quote")
			return
		}
		mhz, ok := frequency(ws[3].Text)
		if !ok {
			bad(ws[3].Span, ws[3].Text+" is not a frequency; write "+
				"the unit as a word of its own")
			return
		}
		switch strings.ToUpper(ws[4].Text) {
		case "MHZ":
		case "KHZ":
			mhz /= 1e3
		case "HZ":
			mhz /= 1e6
		default:
			bad(ws[4].Span, "the unit is MHZ, KHZ or HZ, not "+
				ws[4].Text)
			return
		}
		f.Constraints = append(f.Constraints, Constraint{Kind: Clock,
			Span: st, Port: name, Net: ws[1].Text == "NET", MHz: mhz})
	case "SYSCONFIG":
		for _, w := range ws[1:] {
			a, ok := f.attr(w)
			if !ok {
				bad(w.Span, "expected KEY=VALUE, not "+w.Text)
				return
			}
			if !slices.Contains(lpfSysconfig, a.Name.Text) {
				bad(w.Span, "nextpnr-ecp5 knows no SYSCONFIG key "+
					a.Name.Text)
				return
			}
		}
		f.item(Verbatim, st.Start, st.End)
		return
	default:
		if slices.Contains(lpfSilent, ws[0].Text) {
			f.item(Verbatim, st.Start, st.End)
			return
		}
		ignored()
		return
	}
	f.item(Statement, st.Start, st.End)
}

// head is the start of a statement for a message.
func head(ws []Name) string {
	if len(ws) == 1 {
		return ws[0].Text
	}
	return ws[0].Text + " " + ws[1].Text
}

// attr reads NAME=VALUE.
func (f *File) attr(w Name) (Attr, bool) {
	i := strings.IndexByte(w.Text, '=')
	if i <= 0 {
		return Attr{}, false
	}
	return Attr{f.name(w.Start, w.Start+i),
		f.name(w.Start+i+1, w.End)}, true
}

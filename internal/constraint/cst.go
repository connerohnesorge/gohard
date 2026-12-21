package constraint

import (
	"regexp"
	"strings"
)

// The statements of a CST file. nextpnr-himbaechel matches each line
// against patterns that want upper-case keywords at the start of the
// line, spaces rather than tabs, quoted names and one statement a line
// (measured with 0.11.1), and skips any other line with a warning.
// Gowin EDA is not that strict, so GoHard reads the loose forms too and
// marks them Dropped.
var (
	cstLoc = regexp.MustCompile(`^(?i:IO_LOC)\s+(?:"([^"]+)"\s*|` +
		`([^"\s;]+)\s+)([^\s,;]+)(?:\s*,\s*([^\s;]+))?`)
	cstPort = regexp.MustCompile(`^(?i:IO_PORT)\s+(?:"([^"]+)"\s*|` +
		`([^"\s;]+)\s+)([^;]*)`)
	cstStrictLoc = regexp.MustCompile(
		`^IO_LOC +"[^"]+" +[^ ,;]+(, *[^ ;]+)? *;`)
	cstStrictPort  = regexp.MustCompile(`^IO_PORT +"[^"]+" +[^;]+;`)
	cstStrictClock = regexp.MustCompile(`^CLOCK_LOC +"[^"]+" +` +
		`BUF[GS](\[[0-7]\])?[^;]*;`)
	cstOther = regexp.MustCompile(`^(?i:CLOCK_LOC|INS_LOC|NET_LOC|` +
		`GROUP|REGION|HCLK_LOC|LOC)\b`)
)

func (f *File) cst() {
	for i := 0; i < len(f.Text); {
		eol := f.lineEnd(i)
		f.cstLine(i, eol)
		i = eol + 1
	}
}

func (f *File) cstLine(line, eol int) {
	for at := line; ; {
		for at < eol && isBlank(f.Text[at]) {
			at++
		}
		if at == eol || strings.HasPrefix(f.Text[at:eol], "//") {
			return
		}
		end := eol
		for end > at && isBlank(f.Text[end-1]) {
			end--
		}
		semi := strings.IndexByte(f.Text[at:eol], ';')
		if semi >= 0 {
			end = at + semi + 1
		}
		f.cstStatement(Span{at, end}, at == line)
		if semi < 0 {
			return
		}
		at = end
	}
}

// cstStatement reads one statement; first reports that it starts its
// line.
func (f *File) cstStatement(st Span, first bool) {
	text := f.Text[st.Start:st.End]
	group := func(m []int, n int) (Name, bool) {
		if m[2*n] < 0 {
			return Name{}, false
		}
		return f.name(st.Start+m[2*n], st.Start+m[2*n+1]), true
	}
	port := func(m []int) Name {
		if n, ok := group(m, 1); ok {
			return n
		}
		n, _ := group(m, 2)
		return n
	}
	why := ""
	switch {
	case !first && st.Start > 0 && strings.Contains(
		f.Text[strings.LastIndexByte(f.Text[:st.Start], '\n')+
			1:st.Start], ";"):
		why = "is not alone on its line"
	case !first:
		why = "does not start its line"
	}
	loose := func(strict *regexp.Regexp) string {
		if why == "" && !strict.MatchString(text) {
			return "is not written as KEYWORD \"NAME\" VALUE; with " +
				"spaces"
		}
		return why
	}
	kind := Statement
	if m := cstLoc.FindStringSubmatchIndex(text); m != nil {
		c := Constraint{Kind: Location, Span: st, Port: port(m)}
		for n := 3; n <= 4; n++ {
			if p, ok := group(m, n); ok {
				c.Pins = append(c.Pins, p)
			}
		}
		if s := loose(cstStrictLoc); s != "" {
			c.Dropped = true
			f.problem(st, false, "nextpnr-himbaechel skips this "+
				"IO_LOC, which "+s)
		}
		f.Constraints = append(f.Constraints, c)
	} else if m := cstPort.FindStringSubmatchIndex(text); m != nil {
		c := Constraint{Kind: IO, Span: st, Port: port(m)}
		for _, w := range f.words(st.Start+m[6], st.Start+m[7]) {
			if w.Text == "," {
				continue
			}
			w = f.name(w.Start, w.Start+len(strings.TrimRight(w.Text,
				",")))
			a, ok := f.attr(w)
			if !ok {
				f.problem(w.Span, false, "expected ATTR=VALUE, not "+
					w.Text)
				continue
			}
			c.Attrs = append(c.Attrs, a)
		}
		if s := loose(cstStrictPort); s != "" {
			c.Dropped = true
			f.problem(st, false, "nextpnr-himbaechel skips this "+
				"IO_PORT, which "+s)
		}
		f.Constraints = append(f.Constraints, c)
	} else {
		kind = Verbatim
		if !cstOther.MatchString(text) {
			kind = Invalid
		}
		if !first || !cstStrictClock.MatchString(text) {
			f.problem(st, false, "nextpnr-himbaechel skips "+
				"statements other than IO_LOC, IO_PORT and CLOCK_LOC")
		}
	}
	f.item(kind, st.Start, st.End)
}

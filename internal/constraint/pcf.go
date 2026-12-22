package constraint

import (
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// words splits text[start:end] at white space.
func (f *File) words(start, end int) []Name {
	var out []Name
	for i := start; i < end; {
		if isBlank(f.Text[i]) {
			i++
			continue
		}
		j := i
		for j < end && !isBlank(f.Text[j]) {
			j++
		}
		out = append(out, f.name(i, j))
		i = j
	}
	return out
}

func (f *File) name(start, end int) Name {
	return Name{f.Text[start:end], Span{start, end}}
}

func isBlank(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n' ||
		c == '\v' || c == '\f'
}

// lineEnd returns the offset of the end of the line that starts at i
// without its newline.
func (f *File) lineEnd(i int) int {
	for i < len(f.Text) && f.Text[i] != '\n' {
		i++
	}
	return i
}

// pcf reads the PCF of nextpnr-ice40: one command a line, # comments.
//
//	set_io [-nowarn] [-pullup yes|no] [-pullup_resistor R] PORT PIN
//	set_frequency NET MHZ
func (f *File) pcf() {
	for i := 0; i < len(f.Text); {
		eol := f.lineEnd(i)
		end := i
		for end < eol && f.Text[end] != '#' {
			end++
		}
		if ws := f.words(i, end); len(ws) > 0 {
			f.pcfCommand(ws)
		}
		i = eol + 1
	}
}

func (f *File) pcfCommand(ws []Name) {
	st := Span{ws[0].Start, ws[len(ws)-1].End}
	kind := Statement
	switch ws[0].Text {
	case "set_io":
		c := Constraint{Kind: Location, Span: st}
		args := ws[1:]
		for len(args) > 0 && args[0].Text[0] == '-' {
			opt := args[0]
			args = args[1:]
			switch opt.Text {
			case "-nowarn":
				c.Quiet = true
			case "--warn-no-port":
			case "-pullup", "-pullup_resistor":
				if len(args) == 0 {
					break
				}
				c.Attrs = append(c.Attrs, Attr{opt, args[0]})
				ok := []string{"yes", "no"}
				if opt.Text == "-pullup_resistor" {
					ok = []string{"3P3K", "6P8K", "10K", "100K"}
				}
				if !slices.Contains(ok, args[0].Text) {
					f.problem(args[0].Span, true, opt.Text+" takes "+
						list(ok)+", not "+args[0].Text)
				}
				args = args[1:]
			default:
				f.problem(opt.Span, false,
					"nextpnr-ice40 ignores the option "+opt.Text)
			}
		}
		if len(args) < 2 {
			f.problem(st, true, "expected set_io [options] PORT PIN")
			kind = Invalid
			break
		}
		if len(args) > 2 {
			f.problem(Span{args[2].Start, st.End}, false,
				"nextpnr-ice40 ignores what follows the pin")
		}
		c.Port, c.Pins = args[0], args[1:2:2]
		f.Constraints = append(f.Constraints, c)
	case "set_frequency":
		if len(ws) < 3 {
			f.problem(st, true, "expected set_frequency NET MHZ")
			kind = Invalid
			break
		}
		c := Constraint{Kind: Clock, Span: st, Port: ws[1], Net: true}
		mhz, ok := f.nextpnrFrequency(ws[2])
		if !ok {
			f.problem(ws[2].Span, true, ws[2].Text+
				" is not a frequency in MHz")
		}
		c.MHz = mhz
		f.Constraints = append(f.Constraints, c)
	default:
		f.problem(st, true, "nextpnr-ice40 knows only set_io and "+
			"set_frequency, not "+ws[0].Text)
		kind = Invalid
	}
	f.item(kind, st.Start, st.End)
}

// numberRE is the number that std::stof, which nextpnr uses, reads at
// the start of a word.
var numberRE = regexp.MustCompile(`^[+-]?(?:0[xX][0-9a-fA-F]+|` +
	`(?:[0-9]+\.?[0-9]*|\.[0-9]+)(?:[eE][+-]?[0-9]+)?)`)

// nextpnrFrequency reads a frequency of a PCF or LPF file as nextpnr
// does: it takes the number a word starts with and ignores the rest,
// which gets a warning. A frequency that is not positive is 0.
func (f *File) nextpnrFrequency(w Name) (float64, bool) {
	if v, ok := frequency(w.Text); ok {
		return v, true
	}
	num := numberRE.FindString(w.Text)
	text := num
	if strings.ContainsAny(num, "xX") {
		text += "p0"
	}
	v, err := strconv.ParseFloat(text, 32)
	if err != nil {
		return 0, false
	}
	f.problem(w.Span, false, "nextpnr reads the frequency "+w.Text+
		" as "+num)
	return max(v, 0), true
}

// frequency reads a positive decimal number.
func frequency(s string) (float64, bool) {
	for _, c := range s {
		if (c < '0' || c > '9') && c != '.' && c != 'e' && c != 'E' &&
			c != '-' && c != '+' {
			return 0, false // no hexadecimal, no Inf
		}
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || !(v > 0) {
		return 0, false
	}
	return v, true
}

// list joins choices: "a, b or c".
func list(ss []string) string {
	out := ""
	for i, s := range ss {
		switch {
		case i == 0:
		case i == len(ss)-1:
			out += " or "
		default:
			out += ", "
		}
		out += s
	}
	return out
}

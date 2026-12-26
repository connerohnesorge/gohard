package constraint

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/tcl"
)

// nextpnrSDC reports what nextpnr's own SDC reader refuses in a file
// that other tools may accept (#81): it has two commands, no variables
// and no line continuation, and stops at anything else. ignored gets
// what it reads as something else.
func (f *File) nextpnrSDC(report func(at Span, msg string),
	ignored func(at Span, msg string),
) {
	src := []byte(f.Text)
	cmds, _ := tcl.Split(src) // a syntax error is already a Problem
	for _, c := range cmds {
		end := c.Words[len(c.Words)-1].End
		at := Span{c.Off, end}
		head := c.Words[0]
		opts := map[string][]string{"create_clock": {"-name",
			"-period"}, "set_false_path": {"-from", "-to"}}[head.Text]
		if opts == nil {
			report(Span{head.Off, head.End}, "nextpnr does not read "+
				firstLine(head.Text))
			continue
		}
		if i := strings.IndexAny(f.Text[c.Off:end], "\r\n"); i >= 0 {
			report(at, "nextpnr reads a command from one line only")
			continue
		}
		var seen []string
		for i := 1; i < len(c.Words); i++ {
			w := c.Words[i]
			if strings.HasPrefix(w.Text, "#") {
				break // a comment to nextpnr, though not to Tcl
			}
			if slices.Contains(opts, w.Text) && i+1 < len(c.Words) {
				seen = append(seen, w.Text)
				i++
				w = c.Words[i]
				if head.Text == "create_clock" {
					if _, unit, ok := period(w.Text); ok && unit != "" &&
						seen[len(seen)-1] == "-period" {
						ignored(
							Span{w.Off, w.End},
							"nextpnr takes every period in "+
								"nanoseconds, whatever its unit "+unit,
						)
					}
					continue
				}
			}
			if msg := objects(src, w); msg != "" {
				report(Span{w.Off, w.End}, msg)
			}
		}
		if head.Text == "set_false_path" && len(seen) < 2 {
			report(at, "nextpnr takes set_false_path only with both "+
				"-from and -to")
		}
	}
}

// objects says why nextpnr refuses a word as [get_ports NAME] or one
// of its other two object queries; "" when it does not.
func objects(src []byte, w tcl.Word) string {
	if w.End-w.Off < 2 || src[w.Off] != '[' || src[w.End-1] != ']' {
		return "nextpnr takes no " + firstLine(w.Text) + " here; " +
			"it reads objects only as [get_ports NAME]"
	}
	in, err := tcl.SplitRange(src, w.Off+1, w.End-1)
	if err != nil {
		return err.Reason
	}
	if len(in) != 1 || !slices.Contains([]string{"get_ports",
		"get_nets", "get_pins"}, in[0].Words[0].Text) {
		return "nextpnr reads only get_ports, get_nets and get_pins " +
			"in brackets"
	}
	for _, a := range in[0].Words[1:] {
		if strings.HasPrefix(a.Text, "-") {
			return "nextpnr's " + in[0].Words[0].Text +
				" has no option " + firstLine(a.Text)
		}
	}
	return ""
}

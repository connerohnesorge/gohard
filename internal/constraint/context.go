package constraint

import (
	"slices"
	"strings"
)

// Want is what a constraint file takes at a position (Context).
type Want uint8

// What Context finds.
const (
	WantNothing Want = iota
	WantPort
	WantPin
	WantAttr
	WantValue
)

// Context says what the statement at off takes there, for completion:
// it works on the unfinished statement before off, which Parse can only
// report. start is where the word that a completion replaces starts,
// and attr the attribute whose value is wanted.
func (f *File) Context(off int) (want Want, start int, attr string) {
	off = min(max(off, 0), len(f.Text))
	line := f.Text[strings.LastIndexByte(f.Text[:off], '\n')+1 : off]
	comment := map[Format]string{LPF: "#", CST: "//"}[f.Format]
	if f.Format == PCF || f.Format.Tcl() {
		comment = "#"
	}
	if strings.Contains(line, comment) {
		return WantNothing, off, ""
	}
	if f.Format == LPF || f.Format == CST {
		line = line[strings.LastIndexByte(line, ';')+1:]
	}
	words, last := splitWords(line, f.Format.Tcl())
	start = off - len(last)
	n := len(words)
	if n == 0 {
		return WantNothing, off, ""
	}
	prev := words[n-1]
	attribute := func(from int) (Want, int, string) {
		if n < from {
			return WantNothing, off, ""
		}
		if name, _, ok := strings.Cut(last, "="); ok {
			return WantValue, start + len(name) + 1, name
		}
		return WantAttr, start, ""
	}
	switch f.Format {
	case PCF:
		args := pcfArgs(words[1:])
		switch {
		case strings.HasPrefix(last, "-") || args < 0:
		case args == 0 && (words[0] == "set_io" ||
			words[0] == "set_frequency"):
			return WantPort, start, ""
		case args == 1 && words[0] == "set_io":
			return WantPin, start, ""
		}
	case LPF:
		switch {
		case words[0] == "LOCATE" && prev == "COMP",
			slices.Contains([]string{"IOBUF", "FREQUENCY"},
				words[0]) && prev == "PORT":
			return WantPort, start, ""
		case words[0] == "LOCATE" && prev == "SITE":
			return WantPin, start, ""
		case words[0] == "IOBUF":
			return attribute(3)
		}
	case CST:
		switch {
		case n == 1 && (words[0] == "IO_LOC" || words[0] == "IO_PORT"):
			return WantPort, start, ""
		case n == 2 && words[0] == "IO_LOC":
			return WantPin, start, ""
		case words[0] == "IO_PORT":
			return attribute(2)
		}
	case SDC, QSF, XDC, PDC:
		switch {
		case prev == "get_ports", f.Format == QSF && prev == "-to":
			return WantPort, start, ""
		case prev == "PACKAGE_PIN", f.Format == PDC && prev == "-site":
			return WantPin, start, ""
		case n == 1 && prev == "set_location_assignment" &&
			strings.HasPrefix(last, "PIN_"):
			return WantPin, start + len("PIN_"), ""
		}
	}
	return WantNothing, off, ""
}

// splitWords splits an unfinished statement at blanks; quotes, and in
// Tcl braces and brackets, count as blanks that also end the last
// word.
func splitWords(line string, tcl bool) (words []string, last string) {
	end := 0
	for i := range len(line) {
		c := line[i]
		if c != ' ' && c != '\t' && c != '"' &&
			(!tcl || !strings.ContainsRune("{}", rune(c)) &&
				(c != '[' || i > 0 && !isBlank(line[i-1]))) {
			continue
		}
		if i > end {
			words = append(words, line[end:i])
		}
		end = i + 1
	}
	return words, line[end:]
}

// pcfArgs counts the words that are no options, or returns -1 after an
// option that still needs its value.
func pcfArgs(words []string) int {
	n := 0
	for i := 0; i < len(words); i++ {
		switch {
		case words[i] == "-pullup" || words[i] == "-pullup_resistor":
			if i++; i >= len(words) {
				return -1
			}
		case !strings.HasPrefix(words[i], "-"):
			n++
		}
	}
	return n
}

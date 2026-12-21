package impl

import (
	"regexp"
	"strconv"
	"strings"
)

// The tools write three things into their files that depend on the
// machine and not on the design: the folder Yosys is installed in (in
// src attributes), the banner with the compiler that built Yosys, and
// nextpnr's thread count. They are taken out before hashing; the files
// themselves stay as the tools wrote them.
var (
	techlibPath = regexp.MustCompile(`[^"|\s]*/share/yosys/`)
	creator     = regexp.MustCompile(`("creator": )"[^"\n]*"`)
	threads     = regexp.MustCompile(`("threads": )("[^"\n]*"|[0-9]+)`)
	// logTimes are the run times in tool logs.
	logTimes = regexp.MustCompile(`[0-9]+\.[0-9]+( ?(?:s|sec|ms)\b)`)
	// routerTimes are the two time columns of the router's table.
	routerTimes = regexp.MustCompile(
		`(?m)(\| +)[0-9]+\.[0-9]+ +[0-9]+\.[0-9]+\|$`)
)

// techlib replaces the install folder in a techlib location.
const techlib = "$YOSYS/"

// Normalize takes the parts that depend on the machine out of a file a
// tool wrote.
func Normalize(b []byte) []byte {
	b = techlibPath.ReplaceAllLiteral(b, []byte(techlib))
	b = creator.ReplaceAll(b, []byte(`$1""`))
	return threads.ReplaceAll(b, []byte(`$1""`))
}

// NormalizeLog is Normalize for a tool's log, whose run times it also
// takes out.
func NormalizeLog(b []byte) []byte {
	b = techlibPath.ReplaceAllLiteral(b, []byte(techlib))
	b = logTimes.ReplaceAll(b, []byte("*$1"))
	return routerTimes.ReplaceAll(b, []byte("$1*|"))
}

// parseSrc reads a src attribute: Yosys's file:line.col-line.col, or
// GHDL's file:line.col, several joined with "|". Only places in files
// known accepts are returned, each once.
func parseSrc(src string, known func(string) bool) []Span {
	var out []Span
	for p := range strings.SplitSeq(src, "|") {
		i := strings.LastIndexByte(p, ':')
		if i < 0 || !known(p[:i]) {
			continue
		}
		from, to, _ := strings.Cut(p[i+1:], "-")
		s := Span{Path: p[:i]}
		var ok bool
		if s.Line, s.Column, ok = lineCol(from); !ok {
			continue
		}
		if to != "" {
			if s.EndLine, s.EndColumn, ok = lineCol(to); !ok {
				continue
			}
		}
		dup := false
		for _, o := range out {
			dup = dup || o == s
		}
		if !dup {
			out = append(out, s)
		}
	}
	return out
}

func lineCol(s string) (line, col int, ok bool) {
	l, c, found := strings.Cut(s, ".")
	line, err1 := strconv.Atoi(l)
	col, err2 := strconv.Atoi(c)
	return line, col, found && err1 == nil && err2 == nil && line > 0 &&
		col > 0
}

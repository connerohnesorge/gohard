package rtl

import (
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/span"
)

// SrcLoc is one location of a Yosys src attribute,
// path:line.col-line.col. Lines and columns count from 1, columns count
// bytes, and the end is exclusive: Yosys writes "a&b" at columns 14 to
// 16 as 2.14-2.17. These are the rules of span.Index.LineCol.
type SrcLoc struct {
	Path            string
	Line, Col       int
	EndLine, EndCol int
}

// srcEscaper protects the separator of src lists in paths.
var (
	srcEscaper   = strings.NewReplacer("%", "%25", "|", "%7C")
	srcUnescaper = strings.NewReplacer("%25", "%", "%7C", "|")
)

func (l SrcLoc) String() string {
	return srcEscaper.Replace(l.Path) + ":" + itoa(l.Line) + "." +
		itoa(l.Col) + "-" + itoa(l.EndLine) + "." + itoa(l.EndCol)
}

// Techlib reports whether l points into a Yosys technology library, as
// "/share/ice40/cells_map.v" (YoWASP) or ".../share/yosys/ice40/..."
// (native installs) do, and so is not the user's source.
func (l SrcLoc) Techlib() bool {
	return strings.HasPrefix(l.Path, "/share/") ||
		strings.Contains(l.Path, "/share/yosys/")
}

// parseLoc reads one location: path:line[.col][-line[.col]].
func parseLoc(s string) (SrcLoc, bool) {
	path, pos, ok := cutLast(s, ":")
	if !ok || path == "" {
		return SrcLoc{}, false
	}
	point := func(s string) (line, col int, ok bool) {
		a, b, dot := strings.Cut(s, ".")
		line, err := strconv.Atoi(a)
		if err != nil || line < 1 {
			return 0, 0, false
		}
		if !dot {
			return line, 1, true
		}
		col, err = strconv.Atoi(b)
		return line, col, err == nil && col >= 1
	}
	from, to, ranged := strings.Cut(pos, "-")
	l := SrcLoc{Path: srcUnescaper.Replace(path)}
	if l.Line, l.Col, ok = point(from); !ok {
		return SrcLoc{}, false
	}
	l.EndLine, l.EndCol = l.Line, l.Col
	if ranged {
		l.EndLine, l.EndCol, ok = point(to)
	}
	return l, ok
}

func cutLast(s, sep string) (before, after string, ok bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// ParseSrc splits a src attribute into its locations. Parts that are
// not a location (Yosys accepts any string) are returned in rest.
func ParseSrc(attr string) (locs []SrcLoc, rest []string) {
	if attr == "" {
		return nil, nil
	}
	for _, s := range strings.Split(attr, "|") {
		if l, ok := parseLoc(s); ok {
			locs = append(locs, l)
		} else {
			rest = append(rest, s)
		}
	}
	return locs, rest
}

// FormatSrc joins locations to a src attribute.
func FormatSrc(locs []SrcLoc) string {
	s := make([]string, len(locs))
	for i, l := range locs {
		s[i] = l.String()
	}
	return strings.Join(s, "|")
}

// Texts gives the line index of a file of the design, or nil if its
// text is not at hand.
type Texts func(span.FileID) *span.Index

// Src returns the src attribute of srcs. An origin whose file has no
// index, or that is outside the file, is left out.
func (d *Design) Src(srcs []Span, texts Texts) string {
	var out []SrcLoc
	for _, s := range srcs {
		x := texts(s.File)
		if x == nil || s.Start < 0 || s.End < s.Start || s.End > x.Len() {
			continue
		}
		l := SrcLoc{Path: d.FilePath(s.File)}
		l.Line, l.Col = x.LineCol(s.Start)
		l.EndLine, l.EndCol = x.LineCol(s.End)
		out = append(out, l)
	}
	return FormatSrc(out)
}

// ParseSrc converts a src attribute back to origins in the design's
// files. Everything else, such as techlib locations, is in foreign.
//
// It inverts Src for spans whose ends are neither inside a UTF-8
// sequence nor between a CR and its LF; those are moved back to the
// character's start, as in every other position GoHard prints.
func (d *Design) ParseSrc(attr string, texts Texts) (
	srcs []Span, foreign []string,
) {
	if attr == "" {
		return nil, nil
	}
next:
	for _, s := range strings.Split(attr, "|") {
		l, ok := parseLoc(s)
		for i, f := range d.Files {
			if !ok || f.Path != l.Path {
				continue
			}
			id := span.FileID(i + 1)
			x := texts(id)
			if x == nil {
				break
			}
			start, ok1 := x.OffsetOf(l.Line, l.Col)
			end, ok2 := x.OffsetOf(l.EndLine, l.EndCol)
			if !ok1 || !ok2 || end < start {
				break
			}
			srcs = append(srcs, Span{File: id, Start: start, End: end})
			continue next
		}
		foreign = append(foreign, s)
	}
	return srcs, foreign
}

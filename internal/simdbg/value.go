package simdbg

import (
	"math"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// image writes v, a value of type ty with element type et, the way
// the signals of a stop are written (eval.Value.Image).
func image(ty, et *trace.Type, v trace.Value) string {
	if ty == nil {
		return ""
	}
	if !v.Observed() {
		return "<not observed>"
	}
	switch ty.Kind {
	case trace.Logic:
		return "'" + string(rune(v.Logic())) + "'"
	case trace.Enum:
		if v.Int >= 0 && v.Int < int64(len(ty.Literals)) {
			return ty.Literals[v.Int]
		}
		return strconv.FormatInt(v.Int, 10)
	case trace.Integer:
		return strconv.FormatInt(v.Int, 10)
	case trace.Physical:
		s := strconv.FormatInt(v.Int, 10)
		if len(ty.Units) > 0 {
			s += " " + ty.Units[0].Name
		}
		return s
	case trace.Real:
		s := strconv.FormatFloat(v.Real, 'g', -1, 64)
		if v.Real == math.Trunc(v.Real) && !strings.ContainsAny(s,
			"eIN.") {
			s += ".0"
		}
		return s
	}
	if et == nil {
		return ""
	}
	if s, ok := chars(et, v.Elems); ok {
		return strconv.Quote(s)
	}
	parts := make([]string, len(v.Elems))
	for i, e := range v.Elems {
		parts[i] = image(et, nil, e)
	}
	return "(" + strings.Join(parts, ", ") + ")"
}

// chars is the text of an array of character literals; ok is false for
// another array.
func chars(et *trace.Type, vs []trace.Value) (string, bool) {
	if et.Kind != trace.Logic && et.Kind != trace.Enum {
		return "", false
	}
	b := make([]byte, 0, len(vs))
	for _, v := range vs {
		if et.Kind == trace.Logic {
			b = append(b, v.Logic())
			continue
		}
		if v.Int < 0 || v.Int >= int64(len(et.Literals)) {
			return "", false
		}
		l := et.Literals[v.Int]
		if len(l) != 3 || l[0] != '\'' {
			return "", false
		}
		b = append(b, l[1])
	}
	if len(vs) == 0 && et.Kind == trace.Enum {
		return "", len(et.Literals) > 0 && et.Literals[0][0] == '\''
	}
	return string(b), true
}

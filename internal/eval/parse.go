package eval

import (
	"strconv"
	"strings"
)

// Parse returns the value of type t that the text s denotes, as a
// command line gives it to a generic: a literal of a scalar type (a
// character literal may omit its quotes), or a string, bit string or
// plain characters for an array of a character type. The caller checks
// the value against the subtype.
func Parse(s string, t *Type) (Value, error) {
	s = strings.TrimSpace(s)
	bad := errf(ErrCodeValue, strconv.Quote(s)+" is not a value of "+
		t.Name)
	switch {
	case t.Kind == KindEnum:
		v, err := parseValue(s, t)
		if err != nil && len(s) == 1 {
			if c, cerr := parseValue("'"+s+"'", t); cerr == nil {
				return c, nil
			}
		}
		return v, err
	case t.Kind.IsScalar():
		return parseValue(s, t)
	case t.Kind != KindArray || len(t.Index) != 1 || t.Elem == nil ||
		t.Elem.Kind != KindEnum:
		return Value{}, bad
	}
	chars, ok := stringLiteral(s)
	if !ok {
		return Value{}, bad
	}
	el := make([]Value, len(chars))
	for i := range len(chars) {
		v, err := parseValue("'"+chars[i:i+1]+"'", t.Elem)
		if t.Elem.BaseType() == Character.BaseType() {
			v, err = Enum(t.Elem, int64(chars[i])), nil
		}
		if err != nil {
			return Value{}, bad
		}
		el[i] = v
	}
	n := int64(len(el))
	b := Range{Left: 1, Right: n, Dir: To}
	if t.Constrained() {
		if b = t.Bounds[0]; b.Len() != n {
			return Value{}, LengthError(b.Len(), n)
		}
	} else if ix := t.Index[0]; ix != nil {
		b = Range{Left: ix.Range.Left, Right: ix.Range.Left + n - 1, Dir: To}
		if ix.Range.Dir == Downto {
			b = Range{
				Left:  ix.Range.Left,
				Right: ix.Range.Left - n + 1,
				Dir:   Downto,
			}
		}
		if n > 0 && !ix.Range.Contains(b.Right) {
			return Value{}, bad
		}
	}
	return Array(t, []Range{b}, el), nil
}

// stringLiteral returns the characters of a string or bit string
// literal, or s itself without quotes.
func stringLiteral(s string) (string, bool) {
	q := strings.IndexByte(s, '"')
	if q < 0 {
		return s, true
	}
	if len(s) < q+2 || s[len(s)-1] != '"' {
		return "", false
	}
	body := s[q+1 : len(s)-1]
	if q == 0 {
		body = strings.ReplaceAll(body, `""`, "\x00")
		if strings.Contains(body, `"`) {
			return "", false
		}
		return strings.ReplaceAll(body, "\x00", `"`), true
	}
	var digit int
	switch strings.ToLower(s[:q]) {
	case "b":
		digit = 1
	case "o":
		digit = 3
	case "x":
		digit = 4
	default:
		return "", false
	}
	var out strings.Builder
	for _, c := range strings.ReplaceAll(body, "_", "") {
		n, err := strconv.ParseUint(string(c), 1<<digit, 8)
		if err != nil {
			return "", false
		}
		for i := digit - 1; i >= 0; i-- {
			out.WriteByte('0' + byte(n>>i&1))
		}
	}
	return out.String(), true
}

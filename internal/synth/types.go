package synth

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/eval"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// typeOf returns the IR type of a net that holds v, a value of the
// subtype st, or "" if v has no bits.
func (d *design) typeOf(st *sema.Type, v eval.Value) string {
	w, err := widthOf(v)
	if err != nil || w == 0 {
		return ""
	}
	t := rtl.Type{Width: w}
	base := typeName(st, v.T)
	switch v.Kind() {
	case eval.KindEnum:
		lits := v.T.BaseType().Literals
		switch {
		case isStd(v.T):
			t.Kind, base = rtl.LogicType, "std_ulogic"
		case base == "std.standard.bit":
			t.Kind = rtl.BitType
		default:
			t.Kind = rtl.EnumType
			for i, c := range rtl.BinaryCodes(len(lits)) {
				t.Literals = append(t.Literals,
					rtl.Literal{Name: lits[i], Code: c})
			}
		}
	case eval.KindInteger:
		t.Kind, t.Low, t.High = rtl.IntType, v.T.Range.Low(),
			v.T.Range.High()
	case eval.KindArray:
		t.Kind = rtl.ArrayType
		t.Left, t.Right = 0, int64(len(v.E))-1
		if len(v.B) == 1 {
			t.Left, t.Right = v.B[0].Left, v.B[0].Right
			t.Downto = v.B[0].Dir == eval.Downto
		}
		var et *sema.Type
		if st != nil && !st.Unknown() {
			et = st.ElemType()
		}
		t.Elem = d.typeOf(et, v.E[0])
	case eval.KindRecord:
		t.Kind = rtl.RecordType
		if st == nil || st.Unknown() || len(st.Base().Fields) != len(v.E) {
			return ""
		}
		for i, f := range st.Base().Fields {
			n := d.typeOf(st.FieldType(f), v.E[i])
			if n == "" {
				continue // no bits
			}
			t.Fields = append(t.Fields, rtl.Field{Name: string(f.Name),
				Type: n})
		}
	default:
		return ""
	}
	key := fmt.Sprintf("%s|%+v", base, t)
	if n, ok := d.types[key]; ok {
		return n
	}
	name := base
	for i := 2; d.taken[name]; i++ {
		name = base + "$" + strconv.Itoa(i)
	}
	d.taken[name], d.types[key] = true, name
	t.Name = name
	d.out.Types = append(d.out.Types, t)
	if t.Kind == rtl.EnumType {
		d.enumCodes(st, name)
	}
	return name
}

// typeName is the name of st's base type, with the unit that declares
// it.
func typeName(st *sema.Type, t *eval.Type) string {
	if st == nil || st.Unknown() || st.Base().Decl == nil {
		if t != nil && t.BaseType().Name != "" {
			return strings.ToLower(t.BaseType().Name)
		}
		return "anonymous"
	}
	x := st.Base().Decl
	n := string(x.Name)
	if x.Unit != nil {
		n = string(x.Unit.Library) + "." + string(x.Unit.Name) + "." + n
	}
	return n
}

package rtl

import (
	"fmt"
	"strings"
)

// NamesReset reports whether a name says that a signal is a reset: it
// has rst or reset in it. The words that end in rst are no resets.
func NamesReset(name string) bool {
	n := strings.ToLower(name)
	if strings.Contains(n, "reset") {
		return true
	}
	for {
		before, after, ok := strings.Cut(n, "rst")
		if !ok {
			return false
		}
		word := false
		for _, w := range []string{"fi", "bu", "wo", "thi"} {
			word = word || strings.HasSuffix(before, w)
		}
		if !word {
			return true
		}
		n = after
	}
}

// maxNested bounds the types in one another, as those of a design that is
// not valid may have no end.
const maxNested = 100

// BitName returns what a bit of the net n is in the source if it is in a
// record: path is the way to it, such as "ctl(1).rst", and field the name
// of the innermost field that it belongs to. So the start of a port
// rst_ctl is called start. For any other net both are its own name. If
// the type is not known, ok is false for more than one bit.
func (d *Design) BitName(n *Net, bit int) (path, field string, ok bool) {
	path, field = n.Name, n.Name
	at, width, inside := d.Type(n.Type), n.Width, false
	whole := func() (string, string, bool) {
		if width > 1 && inside {
			path += fmt.Sprintf("[%d]", bit)
		}
		return path, field, at != nil || n.Width == 1
	}
	if at != nil && at.Width != width {
		at = nil
	}
	if at == nil || !d.hasFields(at) {
		return whole()
	}
	for depth := 0; at != nil && bit >= 0 && bit < width; depth++ {
		if depth == maxNested {
			return n.Name, n.Name, false
		}
		if !d.hasFields(at) && !(inside && at.Kind == ArrayType) {
			break
		}
		var next *Type
		if at.Kind == ArrayType {
			if next = d.Type(at.Elem); next == nil || next.Width == 0 {
				return path, field, false
			}
			i := int64(bit / next.Width) // from the right
			if at.Downto {
				i += at.Right
			} else {
				i = at.Right - i
			}
			path += fmt.Sprintf("(%d)", i)
			bit %= next.Width
		} else {
			lo := at.Width
			for _, f := range at.Fields {
				if next = d.Type(f.Type); next == nil {
					return path, field, false
				}
				if lo -= next.Width; bit >= lo {
					path, field = path+"."+f.Name, f.Name
					break
				}
			}
			bit -= lo
			inside = true
		}
		if next == nil {
			return path, field, false
		}
		at, width = next, next.Width
	}
	return whole()
}

// hasFields reports whether t is a record or an array of them.
func (d *Design) hasFields(t *Type) bool {
	for range maxNested {
		if t == nil || t.Kind != ArrayType {
			break
		}
		t = d.Type(t.Elem)
	}
	return t != nil && t.Kind == RecordType
}

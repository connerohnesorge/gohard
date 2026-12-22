package check

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
)

// resets says which inputs m holds active first, as resets, and warns
// of the asynchronous ones whose name does not say that they are, as no
// run starts without them. rule is formal.reset.
//
// Any input that gives a register a constant at a clock edge looks like
// a synchronous reset: "if clear = '1' then n <= 0". One that is not
// called a reset is taken for none, and that is said too.
func resets(m *model.Model, rule string) string {
	const key = " (formal.reset)"
	if rule == "free" {
		return "none" + key
	}
	name := func(r model.ResetInput) string {
		for i, v := range m.Inputs {
			if v.Name == r.Net {
				return ts.BitName(r.Net, r.Bit, m.Width(m.Inputs[i].Node))
			}
		}
		return r.Net
	}
	var all, doubt, not []string
	for _, r := range m.Resets {
		n := name(r)
		if !model.NamesReset(r.Net) {
			doubt = append(doubt, n)
		}
		if r.Low {
			n += " (low)"
		}
		all = append(all, n)
	}
	for _, r := range m.Clears {
		not = append(not, name(r))
	}
	slices.Sort(all)
	slices.Sort(doubt)
	slices.Sort(not)
	out := "none found"
	if len(all) > 0 {
		out = strings.Join(all, ", ") + " active first"
		if rule == "once" {
			out += " and never again" + key
		}
	}
	if len(doubt) > 0 {
		out += "; no run starts without " + strings.Join(doubt, ", ") +
			", though the name does not say reset"
	}
	if len(not) > 0 {
		out += "; not " + strings.Join(not, ", ") +
			", as the name does not say reset"
	}
	return out
}

package check

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/formal/model"
	"github.com/connerohnesorge/gohard/v2/internal/formal/ts"
)

// resets says which inputs m holds active first, as resets, and warns
// of those whose name does not say that they are. rule is formal.reset.
//
// A synchronous reset is any input that gives a register a constant, so
// "if clear = '1' then n <= 0" makes one of clear. Then no run starts
// without it, and with formal.reset: once none has it later.
func resets(m *model.Model, rule string) string {
	const key = " (formal.reset)"
	if rule == "free" {
		return "none" + key
	}
	if len(m.Resets) == 0 {
		return "none found"
	}
	var all, doubt []string
	for _, r := range m.Resets {
		name := r.Net
		for i, v := range m.Inputs {
			if v.Name == r.Net {
				name = ts.BitName(r.Net, r.Bit, m.Width(m.Inputs[i].Node))
			}
		}
		if n := strings.ToLower(r.Net); !strings.Contains(n, "rst") &&
			!strings.Contains(n, "reset") {
			doubt = append(doubt, name)
		}
		if r.Low {
			name += " (low)"
		}
		all = append(all, name)
	}
	slices.Sort(all)
	slices.Sort(doubt)
	out := strings.Join(all, ", ") + " active first"
	if rule == "once" {
		out += " and never again" + key
	}
	if len(doubt) > 0 {
		out += "; no run starts without " + strings.Join(doubt, ", ") +
			", though the name does not say reset"
	}
	return out
}

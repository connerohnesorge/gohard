package prove

import (
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// Antecedent reports whether p is no property of the source but the
// cover of the left side of an implication (synth.Options.Antecedents).
func (p *Property) Antecedent() bool {
	return p.Cover && strings.HasSuffix(p.Name, rtl.AntecedentSuffix)
}

// Settle does step i as Decide does, and then the step of its left side
// if it is an implication that is proved: Unreachable means that it
// never had anything to check. After a sensitivity list that is not
// proved to do no harm comes the step of its example. The steps of these
// alone do nothing.
func (r *Running) Settle(i int) error {
	// Other steps may be writing the other properties.
	info := r.c.m.PropInfo
	name := func(j int) string { return Name(info[j].Name) }
	left := func(j int) bool {
		return info[j].Kind == rtl.Cover &&
			strings.HasSuffix(name(j), rtl.AntecedentSuffix)
	}
	if left(i) || strings.HasSuffix(name(i), ExampleSuffix) {
		return nil
	}
	if err := r.Decide(i); err != nil {
		return err
	}
	if r.out.Props[i].Status != Proved {
		// What a finding may show.
		for j := range info {
			if name(j) == name(i)+ExampleSuffix {
				return r.Decide(j)
			}
		}
		return nil
	}
	for j := range info {
		if left(j) && name(j) == name(i)+rtl.AntecedentSuffix {
			return r.Decide(j)
		}
	}
	return nil
}

// Unmet returns why it is not known whether anything meets the left side
// of the implication p, which is proved; "" if it is known, or if p is
// no implication.
func (r *Result) Unmet(p *Property) string {
	if p.Status != Proved {
		return ""
	}
	for _, q := range r.Props {
		if q.Name == p.Name+rtl.AntecedentSuffix && q.Antecedent() &&
			q.Status == Unknown {
			return q.Reason
		}
	}
	return ""
}

// Vacuous reports whether p is an implication that holds since nothing
// meets its left side.
func (r *Result) Vacuous(p *Property) bool {
	return p.Status == Proved && slices.ContainsFunc(r.Props,
		func(q Property) bool {
			return q.Name == p.Name+rtl.AntecedentSuffix &&
				q.Antecedent() && q.Status == Unreachable
		})
}

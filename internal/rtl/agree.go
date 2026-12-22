package rtl

import (
	"errors"
	"fmt"
	"strings"
)

// Verdict is the outcome of comparing an implementation value with a
// reference value under the agreement law (docs/semantics.md, Q6). The
// constants are ordered from best to worst.
type Verdict uint8

const (
	// Equal means that the reference is defined and the values are the
	// same.
	Equal Verdict = iota
	// Refined means that the reference is U, X, W or -, so any value is
	// allowed.
	Refined
	// Unknown means that the reference is defined but the implementation is
	// x.
	// Only a four-valued implementation (the cycle evaluator) can give
	// it: the reference decided on a metavalue, for example an if whose
	// condition compares a U. It is not a proof of disagreement, but
	// the law's precondition does not hold at this point.
	Unknown
	// Mismatch means that both are defined and differ.
	Mismatch
)

// String returns the lower-case name of v.
func (v Verdict) String() string {
	switch v {
	case Equal:
		return "equal"
	case Refined:
		return "refined"
	case Unknown:
		return "unknown"
	}
	return "mismatch"
}

// OK reports whether the law holds for the compared value.
func (v Verdict) OK() bool { return v <= Refined }

// RefineBit compares one bit of an implementation with the reference.
func RefineBit(ref, impl Bit) Verdict {
	switch {
	case ref == X || ref == Dash:
		return Refined
	case ref == impl:
		return Equal
	case impl == X || impl == Dash:
		return Unknown
	}
	return Mismatch
}

// Refine compares two vectors bit by bit and returns the worst verdict.
// Different widths are a Mismatch.
func Refine(ref, impl Const) Verdict {
	if len(ref) != len(impl) {
		return Mismatch
	}
	v := Equal
	for i := range ref.Width() {
		v = max(v, RefineBit(ref.Bit(i), impl.Bit(i)))
	}
	return v
}

// Agree compares an implementation value with a value of the simulator,
// given as std_ulogic characters (enumerations, integers and composites
// are first encoded with their Type, so they are always defined).
func Agree(sim string, impl Const) Verdict {
	ref, ok := FromStd(sim)
	if !ok {
		return Mismatch
	}
	return Refine(ref, impl)
}

// A Disagreement is one compared point at which the law does not hold.
type Disagreement struct {
	Point   string // hierarchical path of the register or port
	Sample  int    // the sample number (Q4: one per active clock edge)
	Ref     Const
	Impl    Const
	Verdict Verdict
}

func (d Disagreement) String() string {
	return fmt.Sprintf("%s at sample %d: reference %s, got %s (%s)",
		d.Point, d.Sample, d.Ref, d.Impl, d.Verdict)
}

// Agreement checks the agreement law over a run: add every compared
// point at every sample, then read Err. The zero value is ready to use.
type Agreement struct {
	// Counts is the number of compared vectors per Verdict.
	Counts [4]int
	// First holds the first points that are not OK, at most Keep of
	// them (10 if Keep is 0).
	First []Disagreement
	Keep  int
	// AllowUnknown makes Add accept Unknown points. Only samples taken
	// before a design's reset has completed may set it.
	AllowUnknown bool
	// UnknownUntil accepts them in the samples before it only.
	UnknownUntil int

	bad int // the points that broke the law
}

// Add compares one point and returns its verdict.
func (a *Agreement) Add(point string, sample int, ref, impl Const) Verdict {
	v := Refine(ref, impl)
	a.Counts[v]++
	keep := a.Keep
	if keep == 0 {
		keep = 10
	}
	if !v.OK() &&
		!(v == Unknown && (a.AllowUnknown || sample < a.UnknownUntil)) {
		a.bad++
		if len(a.First) < keep {
			a.First = append(a.First,
				Disagreement{point, sample, ref, impl, v})
		}
	}
	return v
}

// Err returns nil if the law held at every point added and there was at
// least one. It says nothing about how many were Refined, which any
// implementation passes: see Counts.
func (a *Agreement) Err() error {
	if a.Counts == [4]int{} {
		return errors.New("no value was compared")
	}
	if a.bad == 0 {
		return nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%d mismatched and %d unknown of %d compared values",
		a.Counts[Mismatch], a.Counts[Unknown],
		a.Counts[0]+a.Counts[1]+a.Counts[2]+a.Counts[3])
	for _, d := range a.First {
		b.WriteString("\n" + d.String())
	}
	return fmt.Errorf("%s", b.String())
}

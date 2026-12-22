package rtltest

import (
	"fmt"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/cycle"
	"github.com/connerohnesorge/gohard/v2/internal/rtl/nettrace"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// Replay checks the agreement law (docs/semantics.md, Q6) on one
// simulation: it drives p with the values the trace gives the input
// ports of the instance at path dut, and after every time step adds
// each output port and each net named like a recorded signal of the
// instance to a, with the step as sample number. The values compared
// are the settled ones: inout ports are compared, not driven.
//
// A record is compared field by field, as the trace has it.
//
// It fails when the trace has no such instance, a port has no signal
// (except an output of an array of composites, which no trace has),
// a type has no encoding, or a value does not fit its net. The caller
// judges a itself.
func Replay(
	t *trace.Trace, dut string, p *cycle.Program, a *rtl.Agreement,
) error {
	return ReplaySteps(t, dut, p, a, nil)
}

// ReplaySteps is Replay that also calls after, if not nil, with the
// settled machine of each time step.
func ReplaySteps(
	t *trace.Trace, dut string, p *cycle.Program, a *rtl.Agreement,
	after func(at trace.Time, m *cycle.Machine),
) error {
	s, err := nettrace.Bind(t, dut, p)
	if err != nil {
		return err
	}
	if n := s.Missing(); n != "" {
		return fmt.Errorf("the trace has no signal %s.%s", dut, n)
	}
	m := p.New()
	return s.Run(m, true, func(n int, at trace.Time) error {
		if after != nil {
			after(at, m)
		}
		s.Compare(m, func(path string, want, got rtl.Const) {
			a.Add(path, n, want, got)
		})
		return nil
	})
}

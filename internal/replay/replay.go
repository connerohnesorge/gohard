// Package replay drives a simulation from a recorded trace (#100): a
// capture, a formal counterexample or cover witness (#96), or an earlier
// run cut down to one unit.
//
// Source.Bind adds one process to an elaborated model. It plays the
// recorded values on the input ports of the top, and on every net a map
// names, as overrides of the net's driving value (sim.Override, a force
// of mode out). It replaces the test bench, so any unit can be the top.
// Every value it drives is marked modeled in the trace of the run, whose
// header has the source "replay" and the hashes of the trace and map.
//
// # Time
//
// An event-time trace plays at its recorded times and delta cycles, and
// the run stops at its last cycle.
//
// A sampled trace gives the value a register loads at each edge of its
// sample clock. Step k of the replay begins at the time of sample k: the
// inputs change, and the clock goes back to its idle level. The edge
// comes Setup later, by default after half a period. The clock is the
// net named like the stream, or the one a "clock" record of the map
// gives. A stream that is no net, such as "tick", has no clock: its
// samples are instants, the signals of "edge" records change as step k
// begins and all others Setup later, so a register does not see an input
// that changes together with its clock (docs/semantics.md, Q4). The run
// stops when the step after the last sample would begin. Plan.Step gives
// the step of a time.
//
// # What is driven
//
// A signal of the trace belongs to the net of the design with its path,
// after the map. Without a map, the paths below the only instance of the
// top's entity in the trace are taken as paths of the top. Driven are:
//
//   - every input and inout port of the top, unless the map says "only";
//   - every net a "name" record of the map gives, for the whole run;
//   - every net an "init" record gives, until the design first drives it;
//   - in a formal trace, every other signal of the design: one with a
//     single value as with "init", the power-up value of a register, and
//     any other as with "name", an X the engine chose anew.
//
// Bind is pure: the same trace, map, options and model give the same
// process.
package replay

import (
	"fmt"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
	"github.com/connerohnesorge/gohard/v2/internal/trace/tracemap"
)

// Gap is what a replay does where the trace has no usable value: one
// that was not observed, an unknown std_ulogic value (U, X, W or -), or
// an input port that is not in the trace.
type Gap uint8

// Gap policies.
const (
	// Fail reports the first gap and runs nothing.
	Fail Gap = iota
	// Hold keeps the last value, element by element; a port that is not
	// in the trace has its default value. A gap with no value before it
	// is an error.
	Hold
	// DriveX drives X; a type without an X is an error.
	DriveX
	// Keep drives U, X, W and - as they are, and leaves a port that is
	// not in the trace alone. A value that was not observed is an error.
	Keep
)

var gapNames = [...]string{Fail: "fail", Hold: "hold", DriveX: "x",
	Keep: "keep"}

func (g Gap) String() string {
	if int(g) < len(gapNames) {
		return gapNames[g]
	}
	return fmt.Sprintf("gap(%d)", uint8(g))
}

// ParseGap returns the policy with the name s.
func ParseGap(s string) (Gap, bool) {
	for i, n := range gapNames {
		if n == s {
			return Gap(i), true
		}
	}
	return 0, false
}

// GapNames are the names of the policies.
func GapNames() []string { return gapNames[:] }

// Source is a recorded trace and how to replay it.
type Source struct {
	Trace *trace.Reader
	// Name is the trace in messages and in the header of the new trace,
	// such as its path in the project.
	Name string
	// ToEnd: a failed assertion does not stop the run, whatever
	// simulation.stop_level says. The run of a proof ends at the
	// violation it is for, and another may come before.
	ToEnd bool
	// Map may be nil. MapName and MapSHA256 name it in the header.
	Map                *tracemap.Map
	MapName, MapSHA256 string
	Gaps               Gap
	// Setup is the time from the start of a step to its clock edge; 0 is
	// half the period of the stream.
	Setup trace.Time
}

// Inputs are the inputs of the trace of a run that replays s.
func (s *Source) Inputs() []trace.Input {
	in := []trace.Input{{Kind: trace.InputTrace, Name: s.Name,
		SHA256: s.Trace.Root()}}
	if s.Map != nil && s.MapName != "" {
		in = append(in, trace.Input{Kind: trace.InputMap, Name: s.MapName,
			SHA256: s.MapSHA256})
	}
	return in
}

// setup is the setup time for stream st.
func (s *Source) setup(st *trace.Stream) trace.Time {
	if s.Setup > 0 {
		return s.Setup
	}
	return st.Period / 2
}

func timeText(t trace.Time) string {
	if t == 0 {
		return "0 fs"
	}
	return config.Time(t).String()
}

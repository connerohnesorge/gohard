package simrun

import (
	"errors"
	"slices"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/sim"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

// errNoTrace stops race detection when a seed's run gave no trace.
var errNoTrace = errors.New("simrun: a run gave no trace")

// Races runs o at every seed in seeds and compares the traces (#29,
// #35): a race-free design gives a byte-identical trace at every seed,
// so a difference is reported as one sim/race warning naming the two
// processes whose in-delta order decided it. It returns no diagnostic
// when the traces agree, or when a run did not finish with a trace
// (that run's own diagnostics say why).
func Races(o Options, seeds []uint64) []diag.Diagnostic {
	if len(seeds) < 2 {
		return nil
	}
	o.Stream = nil
	var model *sim.Model
	run := func(seed uint64) (sim.RaceRun, error) {
		ro := o
		ro.Seed = seed
		ro.Orders = &sim.OrderLog{}
		ro.Coverage = false // the run's own coverage is the main run's
		out := Run(ro)
		if out.Trace == nil || out.Model == nil {
			return sim.RaceRun{}, errNoTrace
		}
		if model == nil {
			model = out.Model
		}
		return sim.RaceRun{Seed: seed, Trace: out.Trace,
			Orders: ro.Orders.Orders}, nil
	}
	first, err := run(seeds[0])
	if err != nil {
		return nil
	}
	ds, err := sim.CheckRaces(model, seeds,
		func(seed uint64) (sim.RaceRun, error) {
			if seed == seeds[0] {
				return first, nil
			}
			return run(seed)
		})
	if err != nil {
		return nil
	}
	return ds
}

// StreamRaces is Races of seed 0 and the finished run out of o, which
// wrote to o.Stream. It records seed 0 without storing it and compares
// the chunk hashes; only when they differ are both runs recorded in
// memory to find the processes.
func StreamRaces(o Options, out Outcome) []diag.Diagnostic {
	if out.Seed == 0 || !out.Recorded {
		return nil
	}
	ro := o
	ro.Seed, ro.Coverage, ro.Orders = 0, false, nil
	ro.Stream = trace.NewStreamWriter(trace.StreamOptions{
		DumpScope: o.Sim.DumpScope})
	ref := Run(ro)
	if !ref.Recorded || ref.End == out.End &&
		slices.Equal(ref.Chunks, out.Chunks) {
		return nil
	}
	return Races(o, []uint64{0, out.Seed})
}

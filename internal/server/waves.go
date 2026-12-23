package server

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// Waves relates the signals of a run's trace to the source and to each
// other (#76). The Simulator makes it from the elaborated model.
type Waves struct {
	// Signals are the recorded signals, sorted by path. A record is one
	// signal per field.
	Signals []WaveSignal
	// Processes are the processes of the design.
	Processes []WaveProcess
}

// WaveSignal is one recorded signal.
type WaveSignal struct {
	// Path is its path in the trace and in the waveform file.
	Path string
	// URI and Span are the name in its declaration; URI is "" for one
	// in a bundled library.
	URI  string
	Span Span
	// Drivers and Loads are the processes that drive and that read any
	// element of its net: indexes into Waves.Processes, ascending.
	Drivers, Loads []int
	// Nets are the nets of its elements: signals that share one are
	// connected through ports.
	Nets []int32
}

// WaveProcess is one process or concurrent statement.
type WaveProcess struct {
	Path string
	// Reads and Drives are indexes into Waves.Signals, ascending: the
	// signals by the names the process uses.
	Reads, Drives []int
}

// Find returns the index of the signal called path; the case of basic
// identifiers does not matter.
func (w *Waves) Find(path string) (int, bool) {
	if w == nil {
		return 0, false
	}
	i, ok := slices.BinarySearchFunc(w.Signals, path,
		func(s WaveSignal, p string) int {
			return strings.Compare(s.Path, p)
		})
	if ok {
		return i, true
	}
	for i, s := range w.Signals {
		if strings.EqualFold(s.Path, path) {
			return i, true
		}
	}
	return 0, false
}

// Declared returns the signals whose declared name in the document uri
// overlaps sp.
func (w *Waves) Declared(uri string, sp Span) []int {
	if w == nil {
		return nil
	}
	var out []int
	for i, s := range w.Signals {
		if s.URI != "" && docKey(s.URI) == docKey(uri) &&
			s.Span.Start <= sp.End &&
			sp.Start <= s.Span.End {
			out = append(out, i)
		}
	}
	return out
}

// DriversOf returns the paths of the signals that signal i depends on:
// for each process that drives its net, the name the process drives it
// by, at the other end of a port, and the signals the process reads.
func (w *Waves) DriversOf(i int) []string {
	return w.via(i, w.Signals[i].Drivers, func(p *WaveProcess) (net,
		others []int,
	) {
		return p.Drives, p.Reads
	})
}

// LoadsOf returns the paths of the signals that depend on signal i: for
// each process that reads its net, the name it reads it by and the
// signals the process drives.
func (w *Waves) LoadsOf(i int) []string {
	return w.via(i, w.Signals[i].Loads, func(p *WaveProcess) (net,
		others []int,
	) {
		return p.Reads, p.Drives
	})
}

func (w *Waves) via(i int, procs []int,
	of func(*WaveProcess) (net, others []int),
) []string {
	mine := map[int32]bool{} // lookup only
	for _, n := range w.Signals[i].Nets {
		mine[n] = true
	}
	var all []int
	for _, p := range procs {
		net, others := of(&w.Processes[p])
		for _, s := range net {
			if slices.ContainsFunc(w.Signals[s].Nets,
				func(n int32) bool { return mine[n] }) {
				all = append(all, s)
			}
		}
		all = append(all, others...)
	}
	slices.Sort(all)
	var out []string
	for _, s := range slices.Compact(all) {
		if s != i {
			out = append(out, w.Signals[s].Path)
		}
	}
	return out
}

// ProcessNames returns the paths of processes.
func (w *Waves) ProcessNames(procs []int) []string {
	out := []string{}
	for _, p := range procs {
		out = append(out, w.Processes[p].Path)
	}
	return out
}

// WaveCursor is the time at which the editor shows the values of a run.
type WaveCursor struct {
	Testbench string
	At        trace.Time
	// Delta picks a delta cycle of At; nil is the value the signal
	// settles on, which a waveform viewer shows.
	Delta *uint32
}

// Time is the cursor's time as text: "25 ns", or "25 ns + 1 delta".
func (c WaveCursor) Time() string {
	s := config.Time(c.At).String()
	if c.Delta != nil {
		s += " + " + strconv.FormatUint(uint64(*c.Delta), 10) + " delta"
	}
	return s
}

// WaveValue is the value of a signal at a cursor.
type WaveValue struct {
	Signal string `json:"signal"`
	Value  string `json:"value"`
	// Since and Delta are when the signal took the value.
	Since string `json:"since"`
	Delta uint32 `json:"delta"`
	// Deltas are every value the signal took at the cursor's time, for
	// picking a delta. The waveform file has only the last.
	Deltas []DeltaValue `json:"deltas,omitempty"`
}

// DeltaValue is the value of a signal from a delta cycle on.
type DeltaValue struct {
	Delta uint32 `json:"delta"`
	Value string `json:"value"`
}

// openRun reads the files of a run's trace.
func openRun(f trace.Files) (*trace.Reader, error) {
	objects := map[string][]byte{}
	for _, o := range f.Objects {
		objects[o.Hash] = o.Data
	}
	return trace.NewReader(f.Data, func(hash string) ([]byte, error) {
		b, ok := objects[hash]
		if !ok {
			return nil, errors.New("chunk " + hash + " is missing")
		}
		return b, nil
	})
}

// ValueOf returns the value of the signal path at c: trace.ValueAt, or
// trace.ValueAtDelta when c picks a delta. ok is false for a signal that
// is not recorded.
func ValueOf(r *trace.Reader, path string, c WaveCursor) (v WaveValue,
	ok bool, err error,
) {
	i := slices.IndexFunc(r.Decls().Signals, func(s trace.Signal) bool {
		return s.Path == path
	})
	if i < 0 {
		return v, false, nil
	}
	val, ch, ok, err := r.ValueAt(path, c.At)
	if c.Delta != nil {
		val, ch, ok, err = r.ValueAtDelta(path, c.At, *c.Delta)
	}
	if err != nil || !ok {
		return v, false, err
	}
	text := func(v trace.Value) string {
		d := r.Decls()
		return d.FormatValue(d.SignalType(i), v)
	}
	v = WaveValue{Signal: path, Value: text(val),
		Since: config.Time(ch.Time).String(), Delta: ch.Delta}
	for e, err := range r.EntriesFrom(c.At, 0) {
		if err != nil {
			return v, false, err
		}
		if t, _ := e.Pos(); t != c.At {
			break
		}
		if !e.IsEvent && e.Change.Signal == i {
			v.Deltas = append(v.Deltas, DeltaValue{e.Change.Delta,
				text(e.Change.Value)})
		}
	}
	return v, true, nil
}

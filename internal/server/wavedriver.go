package server

import (
	"context"
	"errors"
	"path/filepath"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
	"github.com/connerohnesorge/gohard/v3/internal/trace/waveform"
	"github.com/connerohnesorge/gohard/v3/internal/wcp"
)

// waveShell is the Driver's side of the waveform viewer (#76): the
// connection and the wait for it. Nothing here blocks the server for
// longer than env.NetTimeout.
type waveShell struct {
	conn env.NetConn
	// tries, when above 0, are the dials left while a Surfer the server
	// started comes up.
	tries int
	// wake is the channel of the next event; timed reports that it also
	// fires when the viewer owes an answer for too long.
	wake  <-chan time.Time
	timed bool
	// due is when the viewer must have given the answer after the first
	// answers ones, zero while it owes none. last is set once receive
	// has looked after that time: an answer may have come while the
	// server was busy.
	due     time.Time
	answers uint64
	last    bool
	// next is the number of steps before which a busy server takes no
	// input of the viewer.
	next uint64
	// off is set in a replay: the recorded events are the viewer.
	off bool
	// record, when set, is told every event before the core.
	record func(WaveEvent)
}

// WaveEvent is a WaveDialed or a WaveInput in a recorded session.
type WaveEvent struct {
	Dialed bool
	Data   []byte
	Err    string
}

func (e WaveEvent) body() Body {
	if e.Dialed {
		return WaveDialed{Err: e.Err}
	}
	return WaveInput{Data: e.Data, Err: e.Err}
}

// How a Surfer that was started is waited for.
const (
	dialEvery = 250 * time.Millisecond
	dialTries = 80
)

// waveEvery is how many steps a busy server runs for each input of the
// viewer, so one that never stops sending cannot stop other work.
const waveEvery = 8

// surferScript is a Surfer command file: the server of its waveform
// control protocol is off by default.
const (
	surferScript     = "wcp_server_start\n"
	surferScriptName = ".gohard/surfer.sucl"
)

func (d *Driver) waveEvent(e WaveEvent) {
	if d.done {
		return
	}
	if d.wave.record != nil {
		d.wave.record(e)
	}
	d.PushWave(e)
}

// PushWave queues an event of the viewer without running the core.
func (d *Driver) PushWave(e WaveEvent) {
	if !d.done {
		d.State = d.State.Push(e.body(), PriorityClient)
	}
}

// performWave performs the effects of wave.go.
func (d *Driver) performWave(e Effect) {
	w := &d.wave
	switch e := e.(type) {
	case ExportWave:
		d.State = d.State.Push(exportWave(d.env.FS, e), PriorityResult)
	case DialWave:
		if w.off {
			return
		}
		if d.dial() == nil {
			return
		}
		if err := d.startSurfer(e.Root); err != nil {
			d.waveEvent(WaveEvent{Dialed: true, Err: "Surfer does not " +
				"listen on " + wcp.DefaultAddr + ", and " + err.Error() +
				"; docs/editors.md has the setup"})
			return
		}
		w.tries, w.wake = dialTries, nil
	case SendWave:
		if w.conn == nil {
			return
		}
		if err := w.conn.Send(e.Data); err != nil {
			d.closeWave()
			d.waveEvent(WaveEvent{Err: reason(err)})
		}
	case CloseWave:
		d.closeWave()
	}
}

func (d *Driver) closeWave() {
	if d.wave.conn != nil {
		_ = d.wave.conn.Close()
	}
	d.wave.conn, d.wave.wake, d.wave.tries = nil, nil, 0
	d.wave.due = time.Time{}
}

// dial makes the connection and tells the core.
func (d *Driver) dial() error {
	if d.env.Net == nil {
		return errors.New("no network")
	}
	c, err := d.env.Net.Dial(wcp.DefaultAddr)
	if err != nil {
		return err
	}
	d.wave.conn, d.wave.wake, d.wave.tries = c, nil, 0
	d.waveEvent(WaveEvent{Dialed: true})
	return nil
}

// startSurfer starts a Surfer that listens.
func (d *Driver) startSurfer(root string) error {
	x := d.env.Executor
	if x == nil {
		x = noViewer{}
	}
	path, err := x.LookPath("surfer")
	if err != nil {
		return errors.New("no surfer is on PATH to start")
	}
	script := filepath.Join(root, filepath.FromSlash(surferScriptName))
	if err := trace.WriteFile(d.env.FS, script,
		[]byte(surferScript)); err != nil {
		return err
	}
	if err := x.Start(env.Command{Path: path,
		Args: []string{"--command-file", script}}); err != nil {
		return errors.New("starting it failed: " + err.Error())
	}
	return nil
}

// Wake returns the channel on which the viewer's next event shows, nil
// when there is no viewer. After a value from it the shell calls Woke.
func (d *Driver) Wake() <-chan time.Time {
	w := &d.wave
	switch {
	case d.done:
		return nil
	case w.tries > 0:
		if w.wake == nil {
			w.wake = d.env.Clock.NewTimer(dialEvery).C()
		}
	case w.conn == nil:
		return nil
	default:
		if d.late() {
			c := make(chan time.Time, 1)
			c <- d.env.Clock.Now()
			return c
		}
		if p := d.State.WavePending(); w.wake == nil || p != w.timed {
			limit := time.Duration(0)
			if p {
				limit = max(w.due.Sub(d.env.Clock.Now()), 1)
			}
			w.wake, w.timed = w.conn.Wake(limit), p
		}
	}
	return w.wake
}

// late reports that the viewer owes an answer for more than WaveTimeout,
// however much else it sends. The core has seen all that receive took.
func (d *Driver) late() bool {
	w := &d.wave
	if w.conn == nil || !d.State.WavePending() {
		w.due = time.Time{}
		return false
	}
	now := d.env.Clock.Now()
	if n := d.State.WaveAnswers(); w.due.IsZero() || n != w.answers {
		w.due, w.answers, w.last = now.Add(WaveTimeout), n, false
		return false
	}
	return w.last && !now.Before(w.due)
}

func (d *Driver) timeOut() {
	d.closeWave()
	d.waveEvent(WaveEvent{Err: "no answer for " + WaveTimeout.String()})
}

// busyWave takes the viewer's input between two steps.
func (d *Driver) busyWave() {
	w := &d.wave
	if w.conn == nil || d.steps < w.next {
		return
	}
	w.next = d.steps + waveEvery
	if d.late() {
		d.timeOut()
		return
	}
	d.receive()
}

// Woke queues what the viewer sent, or that it owes an answer for too
// long, or dials again.
func (d *Driver) Woke() {
	w := &d.wave
	w.wake = nil
	switch {
	case w.tries > 0:
		w.tries--
		if d.dial() != nil && w.tries == 0 {
			d.waveEvent(WaveEvent{Dialed: true, Err: "Surfer was " +
				"started, but it does not listen on " + wcp.DefaultAddr +
				"; docs/editors.md has the setup"})
		}
	case w.conn != nil && (d.late() || !d.receive() && w.timed):
		d.timeOut()
	}
}

// receive queues what has arrived from the viewer, without waiting, and
// reports whether there was anything.
func (d *Driver) receive() bool {
	if d.wave.conn == nil {
		return false
	}
	if w := &d.wave; !w.due.IsZero() &&
		!d.env.Clock.Now().Before(w.due) {
		w.last = true
	}
	b, err := d.wave.conn.Recv()
	if err != nil {
		d.closeWave()
		d.waveEvent(WaveEvent{Err: reason(err)})
		return true
	}
	if len(b) == 0 {
		return false
	}
	d.wave.wake = nil
	d.waveEvent(WaveEvent{Data: b})
	return true
}

// reason is the error of a connection as text without addresses, which
// differ between runs.
func reason(err error) string {
	for {
		u := errors.Unwrap(err)
		if u == nil {
			break
		}
		err = u
	}
	if err.Error() == "EOF" {
		return "it was closed"
	}
	return err.Error()
}

// Settle runs the core until it is idle and the viewer owes nothing: an
// action (`gohard lsp show-waveform`) ends only then. The wait is
// bounded by WaveTimeout for each answer.
func (d *Driver) Settle() error {
	for {
		if err := d.Run(); err != nil {
			return err
		}
		w := &d.wave
		switch {
		case d.done:
			return nil
		case w.tries > 0:
			if err := d.env.Clock.Sleep(context.Background(),
				dialEvery); err != nil {
				return err
			}
			d.Woke()
		case d.late():
			d.timeOut()
		case d.receive():
		case d.State.WavePending() && w.conn != nil:
			<-d.Wake()
			d.Woke()
		default:
			return nil
		}
	}
}

// exportWave performs ExportWave.
func exportWave(fsys env.FS, e ExportWave) WaveExported {
	r := WaveExported{ExportWave: e}
	fst, rd, err := waveform.Write(fsys, e.Trace)
	if err == nil {
		r.FST = fst
		r.Markers, err = markers(rd)
	}
	if err != nil {
		r.Err = "export the waveform: " + err.Error()
	}
	return r
}

// markers are the failed assertions and reports of a run as markers of
// the viewer, the first maxMarkers of them.
func markers(rd *trace.Reader) ([]wcp.Marker, error) {
	var out []wcp.Marker
	for e, err := range rd.Entries() {
		if err != nil {
			return nil, err
		}
		if !e.IsEvent || e.Event.Kind != trace.Assert &&
			e.Event.Kind != trace.Report {
			continue
		}
		if len(out) == maxMarkers {
			break
		}
		out = append(out, wcp.Marker{Time: int64(e.Event.Time),
			Name: e.Event.Severity.String() + ": " +
				oneLine(e.Event.Message)})
	}
	return out, nil
}

// oneLine is the first line of s, of at most 60 characters.
func oneLine(s string) string {
	const limit = 60
	n := 0
	for i, c := range s {
		if c == '\n' || c == '\r' || n == limit {
			return s[:i] + "…"
		}
		n++
	}
	return s
}

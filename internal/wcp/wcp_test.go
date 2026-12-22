package wcp_test

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env"
	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/wcp"
	"github.com/connerohnesorge/gohard/v2/internal/wcp/wcptest"
)

func transcript(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const (
	tb  = "hier_generate_tb."
	fst = "/work/a.fst"
)

// TestCommands: every command encodes to the bytes a recorded Surfer
// understood, in the order of the recording, and every answer parses.
func TestCommands(t *testing.T) {
	want := []wcp.Command{
		wcp.AddVariables(tb + "din"),
		wcp.AddMarkers(wcp.Marker{Time: 1, Name: "x"}),
		wcp.Load("/nonexistent.fst"), wcp.Load(fst),
		wcp.AddVariables(tb + "din"),
		wcp.AddVariables(tb + "dut.lanes(1).u.a"),
		wcp.AddVariables(tb + "nope"),
		wcp.AddScope(tb+"dut", false),
		wcp.AddItems([]string{tb + "dut.dout", tb + "dut"}, false),
		wcp.AddMarkers(wcp.Marker{Time: 10000000, Name: "error: x"}),
		wcp.GetItemList(), wcp.GetItemInfo(1, 2), wcp.GetItemInfo(999),
		wcp.SetCursor(25000000), wcp.SetViewportTo(20000000),
		wcp.SetViewportRange(0, 50000000), wcp.ZoomToFit(0),
		wcp.FocusItem(1), wcp.FocusItem(77),
		wcp.SetItemColor(1, "Yellow"), wcp.Reload(), wcp.GetItemList(),
		wcp.RemoveItems(3, 999), wcp.Clear(), wcp.GetItemList(),
		wcp.Load(fst),
	}
	enc := []string{string(wcp.EncodeGreeting())}
	for _, c := range want {
		enc = append(enc, string(c.Encode()))
	}
	var sent []string
	kinds := map[wcp.Kind]int{}
	for _, l := range strings.Split(transcript(t, "surfer-commands.txt"),
		"\n") {
		if m, ok := strings.CutPrefix(l, "> "); ok &&
			!strings.Contains(m, "bogus") {
			sent = append(sent, m+"\x00")
		}
		if m, ok := strings.CutPrefix(l, "< "); ok && m != "EOF" {
			p, err := wcp.Parse([]byte(m))
			if err != nil {
				t.Errorf("%s: %v", m, err)
			}
			kinds[p.Kind]++
			if p.Name == "get_item_info" && p.Kind == wcp.Response &&
				!reflect.DeepEqual(p.Items, []wcp.Item{
					{Name: tb + "din [13:0]", Type: "Variable", ID: 1},
					{Name: "a [2:0]", Type: "Variable", ID: 2}}) {
				t.Errorf("items %+v", p.Items)
			}
		}
	}
	if !slices.Equal(sent, enc) {
		t.Errorf("sent\n%s\nwant\n%s", strings.Join(enc, "\n"),
			strings.Join(sent, "\n"))
	}
	if want := (map[wcp.Kind]int{wcp.Greeting: 1, wcp.Response: 22,
		wcp.Error: 4, wcp.Event: 3}); !reflect.DeepEqual(kinds, want) {
		t.Errorf("kinds %v, want %v", kinds, want)
	}
}

// run drives a client over the simulated door until it waits for
// nothing, as the shell of the server does. It ends the connection when
// it breaks or stays silent.
type session struct {
	t    *testing.T
	sim  *simenv.Sim
	conn env.NetConn
	c    wcp.Client
	hs   []wcp.Happened
	fail string
}

func open(t *testing.T, sim *simenv.Sim) *session {
	t.Helper()
	conn, err := sim.Env().Net.Dial(wcp.DefaultAddr)
	if err != nil {
		return &session{t: t, sim: sim, fail: err.Error()}
	}
	s := &session{t: t, sim: sim, conn: conn}
	var out []byte
	s.c, out = s.c.Open()
	s.send(out)
	return s
}

func (s *session) end(why string) {
	if s.fail == "" {
		s.fail = why
	}
	var hs []wcp.Happened
	s.c, hs = s.c.Fail(why)
	s.hs = append(s.hs, hs...)
}

func (s *session) send(b []byte) {
	if len(b) > 0 {
		_ = s.conn.Send(b) // Recv reports the end
	}
}

func (s *session) show(tag uint64, v wcp.View) {
	if s.fail != "" {
		return
	}
	c, out, hs := s.c.Show(tag, v)
	s.c, s.hs = c, append(s.hs, hs...)
	s.send(out)
	s.settle()
}

func (s *session) settle() {
	for n := 0; s.fail == "" && s.c.Pending(); n++ {
		if n > 1e5 {
			s.t.Fatal("the client never settles")
		}
		s.poll()
	}
}

func (s *session) poll() {
	<-s.conn.Wake(10 * time.Second)
	b, err := s.conn.Recv()
	switch {
	case err != nil:
		s.end(err.Error())
	case len(b) == 0:
		s.end("no answer")
	default:
		c, out, hs, err := s.c.Receive(b)
		s.c, s.hs = c, append(s.hs, hs...)
		s.send(out)
		if err != nil {
			s.end(err.Error())
		}
	}
}

// done returns the Dones of s by tag; a second one is an error.
func (s *session) done() map[uint64]wcp.Done {
	out := map[uint64]wcp.Done{}
	for _, h := range s.hs {
		if h.Done != nil {
			if _, dup := out[h.Done.Tag]; dup {
				s.t.Errorf("show %d ended twice", h.Done.Tag)
			}
			out[h.Done.Tag] = *h.Done
		}
	}
	return out
}

func surferSim(s *wcptest.Surfer, seed uint64, f simenv.Faults,
) *simenv.Sim {
	return simenv.New(simenv.Options{Seed: seed, Faults: f,
		Listeners: map[string]simenv.Listener{
			wcp.DefaultAddr: {Accept: s.Accept}}})
}

func files(m map[string][]string) func(string) ([]string, bool) {
	return func(f string) ([]string, bool) {
		v, ok := m[f]
		return v, ok
	}
}

func TestShow(t *testing.T) {
	sf := &wcptest.Surfer{Variables: files(map[string][]string{
		"/a.fst": {"t.x", "t.y", "t.z"}, "/b.fst": {"t.x", "t.z"}})}
	s := open(t, surferSim(sf, 0, simenv.Faults{}))
	at := int64(7)
	s.show(1, wcp.View{File: "/a.fst", Variables: []string{"t.x", "t.q",
		"t.y"}, Focus: "t.y", SetMarkers: true, Cursor: &at,
		Markers: []wcp.Marker{{Time: 3, Name: "error"}}})
	if d := s.done()[1]; !slices.Equal(d.Missing, []string{"t.q"}) ||
		d.Errors != nil {
		t.Errorf("done %+v", d)
	}
	if got := sf.Shown(); !slices.Equal(got, []string{"t.x", "t.y",
		"@3 error"}) || sf.Cursor != 7 || sf.Items[sf.Focus] != "t.y" {
		t.Errorf("shows %q, cursor %d, focus %d", got, sf.Cursor,
			sf.Focus)
	}

	// The same again sends nothing but the focus.
	sf.Log = nil
	s.show(2, wcp.View{File: "/a.fst", Variables: []string{"t.x"}})
	if len(sf.Log) != 0 {
		t.Errorf("sent %q for a view that is up", sf.Log)
	}
	if _, ok := s.done()[2]; !ok {
		t.Error("a view that is up already was never done")
	}

	// A rerun reloads and replaces the markers.
	s.show(3, wcp.View{File: "/a.fst", Reload: true, SetMarkers: true,
		Markers: []wcp.Marker{{Time: 5, Name: "note"}}})
	if want := []string{"reload", "remove_items",
		"add_markers"}; !slices.Equal(sf.Log, want) {
		t.Errorf("sent %q, want %q", sf.Log, want)
	}
	if got := sf.Shown(); !slices.Equal(got, []string{"t.x", "t.y",
		"@5 note"}) {
		t.Errorf("shows %q", got)
	}

	// The user removed t.x: showing it again adds it.
	delete(sf.Items, 1)
	s.show(4, wcp.View{File: "/a.fst", Variables: []string{"t.x"},
		Focus: "t.x"})
	if sf.Items[sf.Focus] != "t.x" {
		t.Errorf("focus %d of %v", sf.Focus, sf.Items)
	}

	// Another file: what was shown is added again, where it exists.
	s.show(5, wcp.View{File: "/b.fst", Variables: []string{"t.z"}})
	if got := sf.Shown(); !slices.Equal(got, []string{"t.x", "t.z"}) {
		t.Errorf("shows %q", got)
	}
	if d := s.done()[5]; !slices.Equal(d.Missing, []string{"t.y"}) {
		t.Errorf("done %+v", d)
	}
	if s.fail != "" || s.c.File() != "/b.fst" ||
		!slices.Equal(s.c.Variables(), []string{"t.x", "t.z"}) {
		t.Errorf("ended with %q, %s, %q", s.fail, s.c.File(),
			s.c.Variables())
	}

	// A file Surfer cannot read gives no event: the timeout ends it.
	s.show(6, wcp.View{File: "/none.fst"})
	if d := s.done()[6]; !slices.Equal(d.Errors, []string{"no answer"}) {
		t.Errorf("done %+v", d)
	}
}

// TestTranscripts plays the recorded sessions back.
func TestTranscripts(t *testing.T) {
	play := func(name string) (*wcptest.Transcript, *session) {
		tr := wcptest.NewTranscript(transcript(t, name))
		sim := simenv.New(simenv.Options{
			Listeners: map[string]simenv.Listener{
				wcp.DefaultAddr: {Accept: tr.Accept}}})
		return tr, open(t, sim)
	}
	t.Run("clicks", func(t *testing.T) {
		tr, s := play("surfer-clicks.txt")
		s.settle()
		// The recording opened the file before the client came.
		for _, v := range []string{tb + "din", tb + "dut.lanes(1).u.a"} {
			s.send(wcp.AddVariables(v).Encode())
		}
		var asked []wcp.Asked
		for {
			b, _ := s.conn.Recv()
			if len(b) == 0 {
				break
			}
			for _, m := range strings.Split(strings.TrimSuffix(
				string(b), "\x00"), "\x00") {
				if strings.Contains(m, `"response"`) {
					continue
				}
				_, _, hs, err := s.c.Receive([]byte(m + "\x00"))
				if err != nil {
					t.Fatal(err)
				}
				for _, h := range hs {
					asked = append(asked, *h.Asked)
				}
			}
		}
		v := tb + "dut.lanes(1).u.a"
		if want := []wcp.Asked{{wcp.GotoDeclaration, v},
			{wcp.AddDrivers, v}, {wcp.AddLoads, v}}; !slices.Equal(
			asked, want) || tr.Err != "" {
			t.Errorf("asked %v, %s", asked, tr.Err)
		}
	})
	t.Run("exit", func(t *testing.T) {
		tr, s := play("surfer-exit.txt")
		s.send(wcp.AddVariables(tb + "din").Encode())
		b, err := s.conn.Recv()
		if err != nil || !strings.HasPrefix(string(b),
			wcptest.Greeting) || tr.Err != "" {
			t.Fatalf("got %q, %v, %s", b, err, tr.Err)
		}
		// Surfer is gone: a view that is asked for ends at once.
		s.show(1, wcp.View{File: "/x.fst"})
		s.settle()
		if d := s.done()[1]; !slices.Equal(d.Errors, []string{"EOF"}) {
			t.Errorf("done %+v, fail %q", d, s.fail)
		}
	})
}

// TestBroken: whatever a server that is no viewer answers ends the
// connection with a message.
func TestBroken(t *testing.T) {
	hi := wcptest.Greeting + "\x00"
	for in, want := range map[string]string{
		"HTTP/1.1 400 Bad Request\x00":                      "not a WCP object",
		`{"type":"event","event":"x"}` + "\x00":             "no greeting",
		`{"type":"greeting","version":"9"}` + "\x00":        "WCP version",
		hi + `{"type":"what"}` + "\x00":                     "of type",
		hi + `{"type":"response","command":"ack"}` + "\x00": "to no command",
		hi + `{"type":"response"}` + "\x00":                 "without a command",
		hi + `{"type":"event"}` + "\x00":                    "without a name",
		strings.Repeat("x", wcp.MaxMessage+1):               "more than",
		strings.Repeat("x", wcp.MaxMessage+1) + "\x00":      "more than",
	} {
		_, _, _, err := wcp.Client{}.Receive([]byte(in))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%.60q: %v, want %q", in, err, want)
		}
	}
	// The wrong answer to a command.
	c, _, _ := wcp.Client{}.Show(1, wcp.View{File: "/a"})
	c, _, _, err := c.Receive([]byte(hi))
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err = c.Receive([]byte(`{"type":"response","command":` +
		`"add_markers","ids":[1]}` + "\x00")); err == nil {
		t.Error("took add_markers for the answer to load")
	}
	// What a later version may add is ignored.
	if _, _, hs, err := c.Receive([]byte(`{"type":"event","event":` +
		`"cursor_moved","time":1}` + "\x00")); err != nil || hs != nil {
		t.Errorf("an unknown event: %v, %v", hs, err)
	}
}

// TestFaults: under every fault every Show ends exactly once, a session
// without a failure shows what was asked for, and the same seed gives
// the same session.
func TestFaults(t *testing.T) {
	ended, worked := 0, 0
	for seed := range uint64(300) {
		run := func() (*wcptest.Surfer, *session) {
			sf := &wcptest.Surfer{}
			if seed%5 == 0 {
				sf.ExitAt = int(seed/5)%9 + 1
			}
			s := open(t, surferSim(sf, seed, simenv.Faults{Refuse: 100,
				Drop: 30, Stall: 30, Split: 500}))
			s.show(1, wcp.View{File: "/a", Variables: []string{"p", "q"},
				Focus: "p"})
			s.show(2, wcp.View{File: "/a", Reload: true,
				Variables: []string{"r"}, SetMarkers: true,
				Markers: []wcp.Marker{{Time: 1, Name: "m"}}})
			s.show(3, wcp.View{File: "/b", Variables: []string{"p"}})
			return sf, s
		}
		sf, s := run()
		sf2, s2 := run()
		if !reflect.DeepEqual(s.hs, s2.hs) || s.fail != s2.fail ||
			!slices.Equal(sf.Log, sf2.Log) {
			t.Fatalf("seed %d: two runs differ", seed)
		}
		if s.fail != "" {
			ended++
			ok := true
			for _, h := range s.hs {
				ok = ok && h.Done != nil && len(h.Done.Errors) == 0
			}
			if ok && len(s.hs) == 3 {
				t.Errorf("seed %d: failed with %q, but every view "+
					"is done", seed, s.fail)
			}
			continue
		}
		worked++
		if len(s.done()) != 3 {
			t.Errorf("seed %d: %d views done", seed, len(s.done()))
		}
		if got := sf.Shown(); !slices.Equal(got, []string{"p", "q",
			"r"}) {
			t.Errorf("seed %d: shows %q", seed, got)
		}
	}
	if ended < 30 || worked < 30 {
		t.Errorf("%d sessions failed and %d worked", ended, worked)
	}
}

// TestSplit: where the bytes are split does not matter.
func TestSplit(t *testing.T) {
	in := []byte(wcptest.Greeting + "\x00" +
		`{"type":"response","command":"ack"}` + "\x00" +
		`{"type":"event","event":"waveforms_loaded","source":"/a"}` +
		"\x00" + `{"type":"response","command":"add_variables","ids":` +
		`[4]}` + "\x00" + `{"type":"event","event":"add_loads",` +
		`"variable":"v"}` + "\x00")
	start, _, _ := wcp.Client{}.Show(9, wcp.View{File: "/a",
		Variables: []string{"v"}})
	feed := func(parts ...[]byte) (string, []wcp.Happened) {
		c, sent, all := start, "", []wcp.Happened(nil)
		for _, p := range parts {
			var out []byte
			var hs []wcp.Happened
			var err error
			if c, out, hs, err = c.Receive(p); err != nil {
				t.Fatal(err)
			}
			sent, all = sent+string(out), append(all, hs...)
		}
		return sent, all
	}
	sent, hs := feed(in)
	if len(hs) != 2 || strings.Count(sent, "\x00") != 2 {
		t.Fatalf("sent %q, happened %v", sent, hs)
	}
	for i := range in {
		s, h := feed(in[:i], in[i:])
		if s != sent || !reflect.DeepEqual(h, hs) {
			t.Fatalf("split at %d: sent %q, happened %v", i, s, h)
		}
	}
}

func FuzzReceive(f *testing.F) {
	for _, n := range []string{"commands", "clicks", "exit"} {
		b, err := os.ReadFile("testdata/surfer-" + n + ".txt")
		if err != nil {
			f.Fatal(err)
		}
		var in []byte
		for _, l := range strings.Split(string(b), "\n") {
			if m, ok := strings.CutPrefix(l, "< "); ok {
				in = append(append(in, m...), 0)
			}
		}
		f.Add(in, uint8(3))
	}
	f.Fuzz(func(t *testing.T, in []byte, k uint8) {
		c, _, _ := wcp.Client{}.Show(1, wcp.View{File: "/work/a.fst",
			Variables: []string{"a", "b"}, Focus: "b",
			SetMarkers: true, Markers: []wcp.Marker{{Time: 1}}})
		n := 0
		count := func(hs []wcp.Happened) {
			for _, h := range hs {
				if h.Done != nil {
					n++
				}
			}
		}
		step := int(k) + 1
		for len(in) > 0 {
			p := in[:min(step, len(in))]
			in = in[len(p):]
			next, _, hs, err := c.Receive(p)
			c = next
			count(hs)
			if err != nil {
				break
			}
		}
		_, hs := c.Fail("end")
		count(hs)
		if n != 1 {
			t.Fatalf("the view was done %d times", n)
		}
	})
}

// TestAskedFlood: a viewer that asks for more but never answers cannot
// fill the memory, and its events do not count as answers.
func TestAskedFlood(t *testing.T) {
	c, _, _, err := wcp.Client{}.Receive([]byte(wcptest.Greeting + "\x00"))
	if err != nil {
		t.Fatal(err)
	}
	c, _, _ = c.Show(1, wcp.View{File: "/a"})
	n := c.Answers()
	ask := []byte(`{"type":"event","event":"add_drivers","variable":"q"}` +
		"\x00")
	for i := 0; ; i++ {
		var hs []wcp.Happened
		if c, _, hs, err = c.Receive(ask); err != nil {
			break
		}
		if i > 100_000 {
			t.Fatal("the queue has no bound")
		}
		for range hs {
			c, _, _ = c.Show(0, wcp.View{File: "/a",
				Variables: []string{"b"}})
		}
	}
	if c.Answers() != n {
		t.Error("an event counts as an answer")
	}
	for _, s := range []string{
		`{"type":"event","event":"add_loads","variable":"` +
			strings.Repeat("x", 5000) + `"}`,
	} {
		if _, err := wcp.Parse([]byte(s)); err == nil {
			t.Error("took a path of 5000 bytes")
		}
	}
	m, err := wcp.Parse([]byte(`{"type":"error","message":"` +
		strings.Repeat("é", 5000) + `"}`))
	if err != nil || len(m.Text) > 1100 {
		t.Errorf("%d bytes of error text, %v", len(m.Text), err)
	}
}

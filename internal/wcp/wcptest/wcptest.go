// Package wcptest has the simulated viewers that tests put behind the
// Net door of simenv: Surfer behaves like Surfer 0.7.0 did in the
// recorded sessions of internal/wcp/testdata, and a Transcript plays
// one recorded session back.
package wcptest

import (
	"bytes"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
)

// Greeting is the greeting of Surfer 0.7.0.
const Greeting = `{"type":"greeting","version":"0","commands":[` +
	`"add_variables","set_viewport_to","cursor_set","reload",` +
	`"add_scope","add_items","get_item_list","set_item_color",` +
	`"get_item_info","clear_item","focus_item","clear","load",` +
	`"zoom_to_fit","add_markers","set_viewport_range_to"]}`

// Surfer is a simulated viewer with one window. Connections share it,
// one after the other.
type Surfer struct {
	// Variables returns the variables of a file, ok false when it
	// cannot be read. Nil: every variable is in every file.
	Variables func(file string) (names []string, ok bool)
	// ExitAt, when above 0, ends the program at that command, counted
	// from 1 over all connections.
	ExitAt int
	// Click, when set, is asked after every command for the events of
	// the user's clicks ("goto_declaration", path).
	Click func(command string) (event, variable string)

	// File is the open file; Items are the displayed items by id.
	File   string
	Items  map[int]string
	Cursor int64
	Focus  int
	// Log are the commands received, by name.
	Log  []string
	last int
}

// Accept implements simenv.Listener.Accept.
func (s *Surfer) Accept() simenv.Peer {
	if s.Items == nil {
		s.Items = map[int]string{}
	}
	return &surferConn{s: s}
}

type surferConn struct {
	s   *Surfer
	buf []byte
}

// Receive implements simenv.Peer.
func (c *surferConn) Receive(p []byte) (reply []byte, closed bool) {
	c.buf = append(c.buf, p...)
	for {
		i := bytes.IndexByte(c.buf, 0)
		if i < 0 {
			return reply, false
		}
		body := c.buf[:i]
		c.buf = c.buf[i+1:]
		out, ok := c.s.message(body)
		if !ok {
			return reply, true
		}
		for _, m := range out {
			reply = append(append(reply, m...), 0)
		}
	}
}

// Shown returns the names of the displayed items in order of their ids.
func (s *Surfer) Shown() []string {
	var out []string
	for i := range s.last + 1 {
		if n, ok := s.Items[i]; ok {
			out = append(out, n)
		}
	}
	return out
}

func (s *Surfer) message(body []byte) (out []string, ok bool) {
	var m struct {
		Type, Command, Source string
		Variables             []string
		Markers               []struct {
			Time int64
			Name string
		}
		IDs       []int
		ID        int
		Timestamp int64
	}
	if json.Unmarshal(body, &m) != nil {
		return nil, false
	}
	if m.Type == "greeting" {
		return []string{Greeting}, true
	}
	s.Log = append(s.Log, m.Command)
	if s.ExitAt > 0 && len(s.Log) >= s.ExitAt {
		return nil, false
	}
	const ack = `{"type":"response","command":"ack"}`
	refuse := func(text string) []string {
		return []string{fmt.Sprintf(`{"type":"error","error":%q,`+
			`"arguments":[],"message":%q}`, m.Command, text)}
	}
	loaded := func() string {
		b, _ := json.Marshal(s.File)
		return `{"type":"event","event":"waveforms_loaded","source":` +
			string(b) + `}`
	}
	ids := func(names []string) []string {
		n := []int{}
		for _, v := range names {
			s.last++
			s.Items[s.last] = v
			n = append(n, s.last)
		}
		b, _ := json.Marshal(n)
		return []string{fmt.Sprintf(`{"type":"response","command":%q,`+
			`"ids":%s}`, m.Command, b)}
	}
	switch m.Command {
	case "load":
		out = []string{ack}
		if _, ok := s.names(m.Source); ok {
			s.File, s.Items, s.last = m.Source, map[int]string{}, 0
			out = append(out, loaded())
		}
	case "reload":
		out = []string{ack}
		if s.File != "" {
			out = append(out, loaded())
		}
	case "add_variables":
		if s.File == "" {
			out = refuse("Can't add signals. No waveform loaded")
			break
		}
		all, _ := s.names(s.File)
		var have []string
		for _, v := range m.Variables {
			if s.Variables == nil || slices.Contains(all, v) {
				have = append(have, v)
			}
		}
		out = ids(have)
	case "add_markers":
		if s.File == "" {
			out = refuse("No waveform loaded")
			break
		}
		var names []string
		for _, k := range m.Markers {
			names = append(names, fmt.Sprintf("@%d %s", k.Time, k.Name))
		}
		out = ids(names)
	case "remove_items":
		for _, i := range m.IDs {
			delete(s.Items, i)
		}
		out = []string{ack}
	case "focus_item":
		if _, ok := s.Items[m.ID]; !ok {
			out = refuse(fmt.Sprintf("No item with ID "+
				"DisplayedItemRef(%d)", m.ID))
			break
		}
		s.Focus = m.ID
		out = []string{ack}
	case "set_cursor":
		s.Cursor = m.Timestamp
		out = []string{ack}
	default:
		return nil, false // Surfer closes the connection
	}
	if s.Click != nil {
		if ev, v := s.Click(m.Command); ev != "" {
			b, _ := json.Marshal(v)
			out = append(out, fmt.Sprintf(`{"type":"event",`+
				`"event":%q,"variable":%s}`, ev, b))
		}
	}
	return out, true
}

func (s *Surfer) names(file string) ([]string, bool) {
	if s.Variables == nil {
		return nil, true
	}
	return s.Variables(file)
}

// Transcript is a recorded session: "> " starts a message of the client,
// "< " one of the viewer, and "< EOF" is where the viewer closed the
// connection. Other lines are comments.
type Transcript struct {
	Lines []string
	// Err is where the client left the transcript, "" while it follows
	// it.
	Err string
	buf []byte
}

// NewTranscript reads the text of a transcript. Each old, new pair of
// replace is replaced in it: a path of the recording by one of the test.
func NewTranscript(text string, replace ...string) *Transcript {
	t := &Transcript{}
	text = strings.NewReplacer(replace...).Replace(text)
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "> ") || strings.HasPrefix(l, "< ") {
			t.Lines = append(t.Lines, l)
		}
	}
	return t
}

// Receive implements simenv.Peer: it checks what the client sends
// against the transcript and answers from it.
func (t *Transcript) Receive(p []byte) (reply []byte, closed bool) {
	t.buf = append(t.buf, p...)
	for {
		i := bytes.IndexByte(t.buf, 0)
		if i < 0 {
			return reply, false
		}
		got := "> " + string(t.buf[:i])
		t.buf = t.buf[i+1:]
		want := "the end"
		if len(t.Lines) > 0 {
			want = t.Lines[0]
		}
		if got != want {
			if t.Err == "" {
				t.Err = "sent " + got + "\nwant " + want
			}
			return reply, true
		}
		t.Lines = t.Lines[1:]
		for len(t.Lines) > 0 && t.Lines[0][0] == '<' {
			m := t.Lines[0][2:]
			t.Lines = t.Lines[1:]
			if m == "EOF" {
				return reply, true
			}
			reply = append(append(reply, m...), 0)
		}
	}
}

// Accept implements simenv.Listener.Accept.
func (t *Transcript) Accept() simenv.Peer { return t }

package wcp

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
)

// View is what Client.Show makes the viewer display. It only adds: what
// the viewer shows already stays.
type View struct {
	// File is the waveform file, as an absolute path. It is loaded
	// unless the viewer has it open.
	File string
	// Reload reads File again when it is open: its content changed.
	Reload bool
	// Variables are paths to add, in order. One the viewer shows
	// already is not added twice.
	Variables []string
	// Focus is one of Variables to select, "" for none.
	Focus string
	// SetMarkers replaces the markers of earlier views by Markers.
	SetMarkers bool
	Markers    []Marker
	// Cursor, when set, moves the cursor.
	Cursor *int64
}

// Done is the end of one Show.
type Done struct {
	Tag uint64
	// Missing are the variables the file does not have.
	Missing []string
	// Errors are the viewer's errors, or why the connection ended.
	Errors []string
}

// Asked is an action of the user in the viewer on a variable: Event is
// GotoDeclaration, AddDrivers or AddLoads.
type Asked struct {
	Event    string
	Variable string
}

// Happened is what the messages of one Receive meant, in order. Each
// entry has one field set.
type Happened struct {
	Done  *Done
	Asked *Asked
}

// maxQueue bounds the operations that may wait for a viewer that asks
// for more.
const maxQueue = 4096

type opKind uint8

const (
	opFile     opKind = iota + 1 // load or reload
	opVariable                   // add_variables, unless shown
	opFocus                      // focus_item
	opRefocus                    // focus_item, not adding it again
	opUnmark                     // remove_items of the old markers
	opMark                       // add_markers
	opCursor                     // set_cursor
	opDone                       // the end of a Show
)

type op struct {
	kind    opKind
	name    string // the file or the variable
	reload  bool
	time    int64
	markers []Marker
	tag     uint64
}

type shown struct {
	name string
	id   ID
}

// Client is the client's side of one connection. The zero value is a
// connection that was just made. Methods never change their receiver.
type Client struct {
	buf     []byte // received, not a whole message yet
	greeted bool

	// queue are the operations to do; when waiting, the viewer has not
	// answered the first one yet.
	queue   []op
	waiting bool
	// acked and loaded are what has arrived of a load: its response
	// and its event, in either order.
	acked, loaded bool

	file    string  // the file the viewer has open, "" when not known
	shown   []shown // the variables added to it
	markers []ID

	missing, errs []string // of the Show in progress

	answers uint64
}

// Open returns the greeting to send first.
func (c Client) Open() (Client, []byte) { return c, EncodeGreeting() }

// Pending reports whether c waits for the viewer: for its greeting or
// for the answer to a command. A shell sets its timeout by it.
func (c Client) Pending() bool { return !c.greeted || len(c.queue) > 0 }

// Answers counts what the viewer has answered: its greeting and each
// command, a load twice. Events do not count, so a shell can tell a
// viewer that only talks from one that answers.
func (c Client) Answers() uint64 { return c.answers }

// File returns the file the viewer has open, "" when it is not known.
func (c Client) File() string { return c.file }

// Variables returns the variables the client added to the open file.
func (c Client) Variables() []string {
	var out []string
	for _, s := range c.shown {
		out = append(out, s.name)
	}
	return out
}

// Show queues the commands that make the viewer display v and returns
// the bytes to send now. The Done with tag is their end: Receive
// reports it, or Show itself when the viewer displays v already.
func (c Client) Show(tag uint64, v View) (Client, []byte, []Happened) {
	q := slices.Clone(c.queue)
	q = append(q, op{kind: opFile, name: v.File, reload: v.Reload})
	for _, n := range v.Variables {
		q = append(q, op{kind: opVariable, name: n})
	}
	if v.SetMarkers {
		q = append(q, op{kind: opUnmark}, op{kind: opMark,
			markers: slices.Clone(v.Markers)})
	}
	if v.Cursor != nil {
		q = append(q, op{kind: opCursor, time: *v.Cursor})
	}
	if v.Focus != "" {
		q = append(q, op{kind: opFocus, name: v.Focus})
	}
	q = append(q, op{kind: opDone, tag: tag})
	c.queue = q
	return c.next()
}

// id returns the item of the variable name.
func (c *Client) id(name string) (ID, bool) {
	for _, s := range c.shown {
		if s.name == name {
			return s.id, true
		}
	}
	return 0, false
}

// next starts operations until one waits for the viewer.
func (c Client) next() (Client, []byte, []Happened) {
	var out []byte
	var hs []Happened
	for c.greeted && !c.waiting && len(c.queue) > 0 {
		o := c.queue[0]
		var cmd Command
		switch o.kind {
		case opFile:
			switch {
			case c.file != o.name:
				cmd = Load(o.name)
			case o.reload:
				cmd = Reload()
			}
			c.acked, c.loaded = false, false
		case opVariable:
			if _, ok := c.id(o.name); !ok {
				cmd = AddVariables(o.name)
			}
		case opFocus, opRefocus:
			if id, ok := c.id(o.name); ok {
				cmd = FocusItem(id)
			}
		case opUnmark:
			if len(c.markers) > 0 {
				cmd = RemoveItems(c.markers...)
			}
		case opMark:
			if len(o.markers) > 0 {
				cmd = AddMarkers(o.markers...)
			}
		case opCursor:
			cmd = SetCursor(o.time)
		case opDone:
			hs = append(hs, Happened{Done: &Done{Tag: o.tag,
				Missing: c.missing, Errors: c.errs}})
			c.missing, c.errs = nil, nil
		}
		if cmd.Name == "" {
			c.queue = c.queue[1:]
			continue
		}
		c.waiting = true
		out = append(out, cmd.Encode()...)
	}
	return c, out, hs
}

// Receive takes bytes from the viewer and returns the bytes to send and
// what happened. An error means that the other end does not speak the
// protocol: the connection is of no use any more, and the caller ends it
// with Fail.
func (c Client) Receive(data []byte) (Client, []byte, []Happened, error) {
	buf := append(slices.Clip(c.buf), data...)
	c.buf = nil
	var out []byte
	c, out, hs := c.next()
	for {
		body, rest, ok, err := split(buf)
		if err != nil {
			return c, out, hs, err
		}
		if !ok {
			c.buf = rest
			return c, out, hs, nil
		}
		buf = rest
		m, err := Parse(body)
		if err != nil {
			return c, out, hs, err
		}
		var h *Happened
		if c, h, err = c.message(m); err != nil {
			return c, out, hs, err
		}
		if h != nil {
			hs = append(hs, *h)
		}
		var o []byte
		var more []Happened
		c, o, more = c.next()
		out, hs = append(out, o...), append(hs, more...)
	}
}

func (c Client) message(m Message) (Client, *Happened, error) {
	if !c.greeted {
		if m.Kind != Greeting {
			return c, nil, errors.New("no greeting")
		}
		if m.Version != Version {
			return c, nil, fmt.Errorf("WCP version %s, not %s",
				strconv.Quote(m.Version), Version)
		}
		c.greeted = true
		c.answers++
		return c, nil, nil
	}
	switch m.Kind {
	case Event:
		switch m.Name {
		case WaveformsLoaded:
			return c.fileLoaded(m.Source), nil, nil
		case GotoDeclaration, AddDrivers, AddLoads:
			if len(c.queue) > maxQueue {
				return c, nil, errors.New("too many events before the " +
					"answer to a command")
			}
			return c, &Happened{Asked: &Asked{Event: m.Name,
				Variable: m.Variable}}, nil
		}
	case Response, Error:
		c.answers++
		if !c.waiting || c.acked {
			return c, nil, errors.New("an answer to no command")
		}
		o := c.queue[0]
		if m.Kind == Error {
			return c.refused(o, m.Text), nil, nil
		}
		want := "ack"
		switch o.kind {
		case opVariable:
			want = "add_variables"
		case opMark:
			want = "add_markers"
		}
		if m.Name != want {
			return c, nil, fmt.Errorf("the answer %s where %s was due",
				strconv.Quote(m.Name), want)
		}
		return c.answered(o, m), nil, nil
	}
	return c, nil, nil // a greeting or an event of a later version
}

// pop ends the first operation.
func (c Client) pop(then ...op) Client {
	c.queue = append(then, c.queue[1:]...)
	c.waiting, c.acked, c.loaded = false, false, false
	return c
}

func (c Client) answered(o op, m Message) Client {
	switch o.kind {
	case opFile:
		c.acked = true
		if c.loaded {
			return c.opened(o)
		}
		return c // waveforms_loaded follows
	case opVariable:
		if len(m.IDs) == 0 {
			c.missing = append(slices.Clip(c.missing), o.name)
		} else {
			c.shown = append(slices.Clip(c.shown),
				shown{o.name, m.IDs[0]})
		}
	case opMark:
		c.markers = m.IDs
	case opUnmark:
		c.markers = nil
	}
	return c.pop()
}

// refused handles an error answer: the operation is over, except that a
// variable the user removed from the view is added again.
func (c Client) refused(o op, text string) Client {
	if o.kind == opFocus {
		c.shown = slices.DeleteFunc(slices.Clone(c.shown),
			func(s shown) bool { return s.name == o.name })
		return c.pop(op{kind: opVariable, name: o.name},
			op{kind: opRefocus, name: o.name})
	}
	c.errs = append(slices.Clip(c.errs), text)
	return c.pop()
}

func (c Client) fileLoaded(source string) Client {
	if c.waiting && c.queue[0].kind == opFile {
		c.loaded = true
		if c.acked {
			return c.opened(c.queue[0])
		}
		return c
	}
	if source != c.file {
		// The user opened another file.
		c.file, c.shown, c.markers = source, nil, nil
	}
	return c
}

// opened ends a load or reload. A load removed every item, so the
// variables of the last file are added again.
func (c Client) opened(o op) Client {
	if c.file == o.name {
		return c.pop() // a reload
	}
	var again []op
	for _, s := range c.shown {
		again = append(again, op{kind: opVariable, name: s.name})
	}
	c.file, c.shown, c.markers = o.name, nil, nil
	return c.pop(again...)
}

// Fail ends the connection: every Show that is not over is Done with
// the error why. The Client is then the zero value.
func (c Client) Fail(why string) (Client, []Happened) {
	var hs []Happened
	missing, errs := c.missing, c.errs
	for _, o := range c.queue {
		if o.kind == opDone {
			hs = append(hs, Happened{Done: &Done{Tag: o.tag,
				Missing: missing,
				Errors:  append(slices.Clip(errs), why)}})
			missing, errs = nil, nil
		}
	}
	return Client{}, hs
}

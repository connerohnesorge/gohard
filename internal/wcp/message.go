package wcp

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// DefaultAddr is where Surfer listens unless its configuration says
// otherwise (wcp.address).
const DefaultAddr = "127.0.0.1:54321"

// Version is the protocol version of the greeting.
const Version = "0"

// MaxMessage bounds one message from the viewer.
const MaxMessage = 1 << 20

// maxText bounds the text of an error, and maxPath a signal's path: the
// user sees them.
const (
	maxText = 1 << 10
	maxPath = 1 << 12
)

// ID names an item the viewer displays. The viewer chooses it.
type ID uint64

// Item is one displayed item.
type Item struct {
	Name string `json:"name"`
	Type string `json:"type"`
	ID   ID     `json:"id"`
}

// Marker is one marker of add_markers. Time is in units of the file's
// time scale.
type Marker struct {
	Time      int64  `json:"time"`
	Name      string `json:"name,omitempty"`
	MoveFocus bool   `json:"move_focus"`
}

// Kind is the kind of a message from the viewer.
type Kind uint8

// Message kinds.
const (
	Greeting Kind = iota + 1
	Response
	Error
	Event
)

// The events.
const (
	WaveformsLoaded = "waveforms_loaded" // Source
	GotoDeclaration = "goto_declaration" // Variable
	AddDrivers      = "add_drivers"      // Variable
	AddLoads        = "add_loads"        // Variable
)

// Message is one message from the viewer. The fields that its kind does
// not have are zero.
type Message struct {
	Kind Kind
	// Name is the command a Response answers ("ack" for one without a
	// result), or the name of an Event.
	Name string

	Version  string   // Greeting
	Commands []string // Greeting
	IDs      []ID     // Response
	Items    []Item   // Response to get_item_info
	Source   string   // waveforms_loaded: the file
	Variable string   // the other events: its path
	Text     string   // Error
}

// Parse reads one message from the viewer, without its NUL. Fields it
// does not know are ignored.
func Parse(body []byte) (Message, error) {
	var w struct {
		Type     string   `json:"type"`
		Command  string   `json:"command"`
		Event    string   `json:"event"`
		Version  string   `json:"version"`
		Commands []string `json:"commands"`
		IDs      []ID     `json:"ids"`
		Results  []Item   `json:"results"`
		Source   string   `json:"source"`
		Variable string   `json:"variable"`
		Error    string   `json:"error"`
		Message  string   `json:"message"`
	}
	if err := json.Unmarshal(body, &w); err != nil {
		return Message{}, errors.New("a message that is not a WCP " +
			"object: " + clip(body))
	}
	switch w.Type {
	case "greeting":
		return Message{Kind: Greeting, Version: w.Version,
			Commands: w.Commands}, nil
	case "response":
		if w.Command == "" {
			return Message{}, errors.New("a response without a command")
		}
		return Message{Kind: Response, Name: w.Command, IDs: w.IDs,
			Items: w.Results}, nil
	case "error":
		t := w.Message
		if t == "" {
			t = w.Error
		}
		if len(t) > maxText {
			t = strings.ToValidUTF8(t[:maxText], "") + "..."
		}
		return Message{Kind: Error, Name: w.Error, Text: t}, nil
	case "event":
		m := Message{Kind: Event, Name: w.Event, Source: w.Source,
			Variable: w.Variable}
		if m.Name == "" {
			return Message{}, errors.New("an event without a name")
		}
		if len(m.Variable) > maxPath {
			return Message{}, errors.New("an event with a path of more " +
				"than " + strconv.Itoa(maxPath) + " bytes")
		}
		return m, nil
	}
	return Message{}, fmt.Errorf("a message of type %s",
		strconv.Quote(w.Type))
}

func clip(b []byte) string {
	const limit = 60
	if len(b) > limit {
		return strconv.Quote(string(b[:limit])) + "..."
	}
	return strconv.Quote(string(b))
}

// split takes the first message off buf: ok is false until all of it
// has arrived.
func split(buf []byte) (body, rest []byte, ok bool, err error) {
	i := bytes.IndexByte(buf, 0)
	switch {
	case i > MaxMessage, i < 0 && len(buf) > MaxMessage:
		return nil, nil, false, fmt.Errorf("a message of more than %d "+
			"bytes", MaxMessage)
	case i < 0:
		return nil, buf, false, nil
	}
	return buf[:i], buf[i+1:], true, nil
}

// Command is one command to the viewer: its name and its arguments.
type Command struct {
	Name string
	args string // the JSON members after the name
}

// Encode returns the command as sent, with its NUL.
func (c Command) Encode() []byte {
	return []byte(`{"type":"command","command":"` + c.Name + `"` + c.args +
		"}\x00")
}

func command(name string, args ...any) Command {
	c := Command{Name: name}
	for i := 0; i+1 < len(args); i += 2 {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		if err := e.Encode(args[i+1]); err != nil {
			panic(err) // plain data always encodes
		}
		name, _ := args[i].(string)
		c.args += `,"` + name + `":` +
			string(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	}
	return c
}

// EncodeGreeting returns the client's greeting: the events it takes.
func EncodeGreeting() []byte {
	return []byte(`{"type":"greeting","version":"` + Version +
		`","commands":["` + WaveformsLoaded + `","` + GotoDeclaration +
		`","` + AddDrivers + `","` + AddLoads + `"]}` + "\x00")
}

// The commands of version 0.

// Load opens the waveform file source.
func Load(source string) Command {
	return command("load", "source", source)
}

// Reload reads the open file again.
func Reload() Command { return command("reload") }

// AddVariables shows variables by their paths.
func AddVariables(variables ...string) Command {
	return command("add_variables", "variables", list(variables))
}

// AddScope shows the variables of a scope, with those of the scopes in
// it when recursive.
func AddScope(scope string, recursive bool) Command {
	return command("add_scope", "scope", scope, "recursive", recursive)
}

// AddItems shows variables and the variables of scopes.
func AddItems(items []string, recursive bool) Command {
	return command("add_items", "items", list(items), "recursive",
		recursive)
}

// AddMarkers sets markers.
func AddMarkers(markers ...Marker) Command {
	return command("add_markers", "markers", list(markers))
}

// GetItemList asks for the ids of the displayed items.
func GetItemList() Command { return command("get_item_list") }

// GetItemInfo asks for the names and types of items.
func GetItemInfo(ids ...ID) Command {
	return command("get_item_info", "ids", list(ids))
}

// SetItemColor changes the color of an item.
func SetItemColor(id ID, color string) Command {
	return command("set_item_color", "id", id, "color", color)
}

// SetCursor moves the cursor.
func SetCursor(at int64) Command {
	return command("set_cursor", "timestamp", at)
}

// SetViewportTo centers the view on a time.
func SetViewportTo(at int64) Command {
	return command("set_viewport_to", "timestamp", at)
}

// SetViewportRange shows the times start to end.
func SetViewportRange(start, end int64) Command {
	return command("set_viewport_range", "start", start, "end", end)
}

// FocusItem selects an item.
func FocusItem(id ID) Command { return command("focus_item", "id", id) }

// RemoveItems removes items; unknown ids are no error.
func RemoveItems(ids ...ID) Command {
	return command("remove_items", "ids", list(ids))
}

// Clear removes every item.
func Clear() Command { return command("clear") }

// ZoomToFit shows the whole file in a viewport (0 is the first).
func ZoomToFit(viewport int) Command {
	return command("zoom_to_fit", "viewport_idx", viewport)
}

// list makes a nil slice encode as [].
func list[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

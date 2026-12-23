package export

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
)

// The JSON netlist, as yosys -p 'help write_json' describes it.
type (
	jsonFile struct {
		Modules map[string]jsonModule `json:"modules"`
	}
	jsonModule struct {
		Attributes map[string]any      `json:"attributes"`
		Ports      map[string]jsonPort `json:"ports"`
		Cells      map[string]jsonCell `json:"cells"`
		Memories   map[string]any      `json:"memories"`
		Netnames   map[string]jsonNet  `json:"netnames"`
	}
	jsonPort struct {
		Direction string `json:"direction"`
		Bits      []any  `json:"bits"`
		Offset    int    `json:"offset"`
		Upto      int    `json:"upto"`
		Signed    int    `json:"signed"`
	}
	jsonCell struct {
		Type           string            `json:"type"`
		Parameters     map[string]any    `json:"parameters"`
		Attributes     map[string]any    `json:"attributes"`
		PortDirections map[string]string `json:"port_directions"`
		Connections    map[string][]any  `json:"connections"`
	}
	jsonNet struct {
		Bits       []any          `json:"bits"`
		Offset     int            `json:"offset"`
		Upto       int            `json:"upto"`
		Signed     int            `json:"signed"`
		Attributes map[string]any `json:"attributes"`
	}
)

var dirOf = map[string]rtl.Dir{
	"input": rtl.In, "output": rtl.Out, "inout": rtl.InOut,
}

// ReadJSON reads a Yosys JSON netlist. The ports keep the order of the
// text, which is their order in the module. Names that share a bit
// become connections.
func ReadJSON(src []byte) (*Netlist, error) {
	var f jsonFile
	dec := json.NewDecoder(bytes.NewReader(src))
	dec.UseNumber()
	if err := dec.Decode(&f); err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, errors.New("json: text after the netlist")
	}
	order, err := portNames(src)
	if err != nil {
		return nil, fmt.Errorf("json: %w", err)
	}
	out := &Netlist{}
	seen := map[string]bool{}
	for _, name := range slices.Sorted(maps.Keys(f.Modules)) {
		m := f.Modules[name]
		r := jsonReader{
			m:  &Module{ID: unplain(name), Wires: make([]Wire, 1)},
			at: map[string]rtl.SigBit{}, wire: map[string]rtl.NetID{},
		}
		if len(r.m.ID) < 2 {
			return nil, errors.New("json: a module without a name")
		}
		if seen[r.m.ID] { // a and \a
			return nil, fmt.Errorf("json: two modules %s", r.m.ID)
		}
		seen[r.m.ID] = true
		if err := r.module(&m, order[name]); err != nil {
			return nil, fmt.Errorf("json: module %s: %w", name, err)
		}
		out.Modules = append(out.Modules, r.m)
	}
	return out, nil
}

// portNames returns the names of the ports of each module in the order
// of the text, which a Go map loses.
func portNames(src []byte) (map[string][]string, error) {
	out := map[string][]string{}
	dec := json.NewDecoder(bytes.NewReader(src))
	type level struct {
		key    string // of the value that is open or comes next
		object bool
		isKey  bool // the next string is a key
	}
	var at []level
	for {
		t, err := dec.Token()
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if n := len(at); n > 0 && at[n-1].isKey {
			if s, ok := t.(string); ok {
				at[n-1].key, at[n-1].isKey = s, false
				if n == 4 && at[0].key == "modules" &&
					at[2].key == "ports" {
					out[at[1].key] = append(out[at[1].key], s)
				}
				continue
			}
		}
		switch t {
		case json.Delim('{'):
			at = append(at, level{object: true, isKey: true})
			continue
		case json.Delim('['):
			at = append(at, level{})
			continue
		case json.Delim('}'), json.Delim(']'):
			at = at[:len(at)-1]
		}
		if n := len(at); n > 0 {
			at[n-1].isKey = at[n-1].object
		}
	}
}

type jsonReader struct {
	m    *Module
	wire map[string]rtl.NetID
	// at is the bit that stands for each number.
	at map[string]rtl.SigBit
}

func (r *jsonReader) module(m *jsonModule, ports []string) error {
	if len(m.Memories) > 0 {
		return errors.New("a memory object: run memory_collect first")
	}
	var err error
	if r.m.Attrs, err = jsonProps(m.Attributes); err != nil {
		return err
	}
	add := func(name string, w Wire, bits []any) error {
		w.ID, w.Width = unplain(name), len(bits)
		if len(w.ID) < 2 {
			return errors.New("a net without a name")
		}
		if w.Width > rtl.MaxWidth {
			return fmt.Errorf("%s: too wide", name)
		}
		r.wire[name] = rtl.NetID(len(r.m.Wires))
		r.m.Wires = append(r.m.Wires, w)
		return nil
	}
	for i, name := range ports {
		p := m.Ports[name]
		dir, ok := dirOf[p.Direction]
		if !ok {
			return fmt.Errorf("port %s: bad direction %q", name,
				p.Direction)
		}
		if r.wire[name] != 0 {
			return fmt.Errorf("two ports %s", name)
		}
		w := Wire{
			Port: i + 1, Dir: dir, Offset: p.Offset, Upto: p.Upto != 0,
			Signed: p.Signed != 0,
		}
		if n, ok := m.Netnames[name]; ok {
			if w.Attrs, err = jsonProps(n.Attributes); err != nil {
				return err
			}
			if !sameBits(n.Bits, p.Bits) {
				return fmt.Errorf("port %s and its net differ", name)
			}
		}
		if err := add(name, w, p.Bits); err != nil {
			return err
		}
	}
	names := slices.Sorted(maps.Keys(m.Netnames))
	for _, name := range names {
		if r.wire[name] != 0 {
			continue
		}
		n := m.Netnames[name]
		w := Wire{
			Offset: n.Offset, Upto: n.Upto != 0, Signed: n.Signed != 0,
		}
		if w.Attrs, err = jsonProps(n.Attributes); err != nil {
			return err
		}
		if err := add(name, w, n.Bits); err != nil {
			return err
		}
	}
	// The bits of inputs and inouts stand for their numbers, then those
	// of nets, and an output's only if it has the only name.
	for _, name := range ports {
		if p := m.Ports[name]; p.Direction != "output" {
			if err := r.net(name, p.Bits); err != nil {
				return err
			}
		}
	}
	for _, name := range names {
		if _, port := m.Ports[name]; !port {
			if err := r.net(name, m.Netnames[name].Bits); err != nil {
				return err
			}
		}
	}
	for _, name := range ports {
		if p := m.Ports[name]; p.Direction == "output" {
			if err := r.net(name, p.Bits); err != nil {
				return err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(m.Cells)) {
		c := m.Cells[name]
		if err := r.cell(name, &c); err != nil {
			return fmt.Errorf("cell %s: %w", name, err)
		}
	}
	return nil
}

func sameBits(a, b []any) bool {
	return slices.EqualFunc(a, b, func(x, y any) bool {
		n, c, isNum, err := jsonBit(x)
		n2, c2, isNum2, err2 := jsonBit(y)
		return err == nil && err2 == nil && n == n2 && c == c2 &&
			isNum == isNum2
	})
}

// net lets the bits of a net stand for its numbers, and connects them
// where a number has a bit already.
func (r *jsonReader) net(name string, nums []any) error {
	id := r.wire[name]
	var to, from []rtl.SigBit
	for i, x := range nums {
		b := rtl.SigBit{Net: id, Bit: i}
		k, c, isNum, err := jsonBit(x)
		if err != nil {
			return fmt.Errorf("net %s: %w", name, err)
		}
		if isNum {
			first, ok := r.at[k]
			if !ok {
				r.at[k] = b
				continue
			}
			c = first
		}
		to, from = append(to, b), append(from, c)
	}
	if len(to) == 0 {
		return nil
	}
	if w := &r.m.Wires[id]; w.Port != 0 && w.Dir != rtl.Out {
		return fmt.Errorf("the input %s has another driver", name)
	}
	r.m.Conns = append(r.m.Conns,
		Connect{rtl.FromBits(to), rtl.FromBits(from)})
	return nil
}

func jsonBit(x any) (num string, c rtl.SigBit, isNum bool, err error) {
	switch x := x.(type) {
	case json.Number:
		if n, err := x.Int64(); err == nil && n >= 0 {
			return itoa(int(n)), c, true, nil
		}
	case string:
		//nolint:gocritic // recorded proofs
		if len(x) == 1 && strings.Contains("01xz", x) {
			c.Const, _ = rtl.BitOf(x[0])
			return "", c, false, nil
		}
	}
	return "", c, false, fmt.Errorf("bad bit %v", x)
}

func (r *jsonReader) cell(name string, c *jsonCell) (err error) {
	x := Cell{ID: unplain(name), Type: unplain(c.Type)}
	if len(x.ID) < 2 || len(x.Type) < 2 {
		return errors.New("no name or type")
	}
	if x.Params, err = jsonProps(c.Parameters); err != nil {
		return err
	}
	if x.Attrs, err = jsonProps(c.Attributes); err != nil {
		return err
	}
	for _, port := range slices.Sorted(maps.Keys(c.Connections)) {
		p := PortConn{ID: unplain(port)}
		if len(p.ID) < 2 {
			return errors.New("a port without a name")
		}
		if x.Type[0] == '$' {
			p.Dir, p.HasDir = internalDir(x.Type, p.ID), true
		}
		if s, ok := c.PortDirections[port]; ok {
			if p.Dir, p.HasDir = dirOf[s]; !p.HasDir {
				return fmt.Errorf("port %s: bad direction %q", port, s)
			}
		}
		var s []rtl.SigBit
		for _, v := range c.Connections[port] {
			k, b, isNum, err := jsonBit(v)
			if err != nil {
				return fmt.Errorf("port %s: %w", port, err)
			}
			if isNum {
				first, ok := r.at[k]
				if !ok {
					// A net without a name.
					first = rtl.SigBit{Net: rtl.NetID(len(r.m.Wires))}
					r.at[k] = first
					r.m.Wires = append(r.m.Wires,
						Wire{ID: "$net$" + k, Width: 1})
				}
				b = first
			}
			s = append(s, b)
		}
		p.Sig = rtl.FromBits(s)
		x.Ports = append(x.Ports, p)
	}
	r.m.Cells = append(r.m.Cells, x)
	return nil
}

// jsonProps reads attributes or parameters, sorted by name. A string of
// digits is a constant; one with a blank after it is that string.
func jsonProps(m map[string]any) ([]Prop, error) {
	var out []Prop
	for _, k := range slices.Sorted(maps.Keys(m)) {
		p := Prop{ID: unplain(k)}
		switch v := m[k].(type) {
		case string:
			t := strings.TrimLeft(v, "01xz")
			switch {
			case t == "" && v != "":
				p.Value = bits(rtl.Const(v))
			case t != "" && strings.Trim(t, " ") == "":
				p.Value = text(v[:len(v)-1])
			default:
				p.Value = text(v)
			}
		case json.Number:
			n, err := v.Int64()
			if err != nil || n < -1<<31 || n >= 1<<32 {
				return nil, fmt.Errorf("%s: bad number %s", k, v)
			}
			p.Value = Value{Bits: rtl.Int(32, n)}
		default:
			return nil, fmt.Errorf("%s: want a string or a number", k)
		}
		if len(p.ID) < 2 {
			return nil, errors.New("an attribute without a name")
		}
		out = append(out, p)
	}
	return out, nil
}

package export

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

//go:embed netlist.schema.json
var netlistSchema []byte

var parsedSchema = sync.OnceValue(func() map[string]any {
	var s map[string]any
	if err := json.Unmarshal(netlistSchema, &s); err != nil {
		panic(err) // the file is part of the program
	}
	return s
})

// CheckJSON checks that src is a netlist as Yosys's write_json makes
// it: first against netlist.schema.json, then what a schema cannot say,
// that the ports are among the netnames, the directions fit the
// connections, and no bit has two drivers. It returns one line per
// problem.
func CheckJSON(src []byte) []string {
	var v any
	if err := json.Unmarshal(src, &v); err != nil {
		return []string{err.Error()}
	}
	c := checker{}
	c.schema(parsedSchema(), v, "netlist")
	if len(c.probs) > 0 {
		return c.probs
	}
	var n struct {
		Modules map[string]checkModule
	}
	if err := json.Unmarshal(src, &n); err != nil {
		return []string{err.Error()}
	}
	for _, name := range slices.Sorted(maps.Keys(n.Modules)) {
		c.module(n.Modules, name)
	}
	return c.probs
}

// maxProblems ends a check of a file that is wrong all over.
const maxProblems = 50

type checker struct{ probs []string }

func (c *checker) badf(format string, a ...any) {
	if len(c.probs) < maxProblems {
		c.probs = append(c.probs, fmt.Sprintf(format, a...))
	}
}

// schema checks v against the part of JSON Schema that
// netlist.schema.json uses.
func (c *checker) schema(s map[string]any, v any, at string) {
	if ref, ok := s["$ref"].(string); ok {
		defs, _ := parsedSchema()["$defs"].(map[string]any)
		def, _ := defs[strings.TrimPrefix(ref, "#/$defs/")].(map[string]any)
		c.schema(def, v, at)
		return
	}
	if alts, ok := s["anyOf"].([]any); ok {
		for _, x := range alts {
			sub, _ := x.(map[string]any)
			var try checker
			if try.schema(sub, v, at); len(try.probs) == 0 {
				return
			}
		}
		c.badf("%s: %v is not allowed", at, v)
	}
	if enum, ok := s["enum"].([]any); ok && !slices.ContainsFunc(enum,
		func(x any) bool { return x == v }) {
		c.badf("%s: %v is not one of %v", at, v, enum)
	}
	switch s["type"] {
	case "string":
		if _, ok := v.(string); !ok {
			c.badf("%s: %v is no string", at, v)
		}
	case "integer":
		n, ok := v.(float64)
		if !ok || n != float64(int64(n)) {
			c.badf("%s: %v is no integer", at, v)
			return
		}
		if low, ok := s["minimum"].(float64); ok && n < low {
			c.badf("%s: %v is less than %v", at, n, low)
		}
		if high, ok := s["maximum"].(float64); ok && n > high {
			c.badf("%s: %v is more than %v", at, n, high)
		}
	case "array":
		list, ok := v.([]any)
		if !ok {
			c.badf("%s: no array", at)
			return
		}
		items, _ := s["items"].(map[string]any)
		for i, x := range list {
			c.schema(items, x, fmt.Sprintf("%s[%d]", at, i))
		}
	case "object":
		c.object(s, v, at)
	}
}

func (c *checker) object(s map[string]any, v any, at string) {
	obj, ok := v.(map[string]any)
	if !ok {
		c.badf("%s: no object", at)
		return
	}
	required, _ := s["required"].([]any)
	for _, k := range required {
		if _, ok := obj[k.(string)]; !ok {
			c.badf("%s: %v is missing", at, k)
		}
	}
	props, _ := s["properties"].(map[string]any)
	more, _ := s["additionalProperties"].(map[string]any)
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		sub, ok := props[k].(map[string]any)
		if !ok {
			sub = more
		}
		if sub == nil {
			c.badf("%s: unknown key %s", at, k)
			continue
		}
		c.schema(sub, obj[k], at+"."+k)
	}
}

type checkPort struct {
	Direction string
	Bits      []any
}

type checkModule struct {
	Attributes map[string]string
	Ports      map[string]checkPort
	Cells      map[string]struct {
		Type        string
		Dirs        map[string]string `json:"port_directions"`
		Connections map[string][]any
	}
	Netnames map[string]checkPort
}

func (c *checker) module(all map[string]checkModule, name string) {
	m := all[name]
	drivers := map[any]string{}
	drive := func(bits []any, by string) {
		for _, b := range bits {
			if _, ok := b.(float64); !ok {
				c.badf("%s: %s drives the constant %v", name, by, b)
			} else if old := drivers[b]; old != "" {
				c.badf("%s: bit %v has two drivers, %s and %s", name, b,
					old, by)
			} else {
				drivers[b] = by
			}
		}
	}
	known := map[any]bool{}
	for _, k := range slices.Sorted(maps.Keys(m.Netnames)) {
		for _, b := range m.Netnames[k].Bits {
			known[b] = true
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m.Ports)) {
		p := m.Ports[k]
		if n, ok := m.Netnames[k]; !ok || !slices.Equal(n.Bits, p.Bits) {
			c.badf("%s: port %s is no net of the same bits", name, k)
		}
		if p.Direction == "input" {
			drive(p.Bits, "port "+k)
		}
	}
	for _, k := range slices.Sorted(maps.Keys(m.Cells)) {
		x := m.Cells[k]
		of, defined := all[x.Type]
		if !defined && x.Dirs == nil {
			c.badf("%s: cell %s has no port_directions and no module %s",
				name, k, x.Type)
			continue
		}
		for _, p := range slices.Sorted(maps.Keys(x.Dirs)) {
			if _, ok := x.Connections[p]; !ok {
				c.badf("%s: cell %s has no connection %s", name, k, p)
			}
		}
		for _, p := range slices.Sorted(maps.Keys(x.Connections)) {
			bits, dir := x.Connections[p], x.Dirs[p]
			if defined {
				f, ok := of.Ports[p]
				if !ok || len(f.Bits) != len(bits) ||
					dir != "" && dir != f.Direction {
					c.badf("%s: cell %s does not fit port %s of %s", name,
						k, p, x.Type)
				}
				dir = f.Direction
			}
			switch {
			case dir == "":
				c.badf("%s: cell %s: port %s has no direction", name, k, p)
			case dir == "output" && x.Type != "$tribuf" &&
				x.Type != "$_TBUF_":
				drive(bits, "cell "+k)
			}
			for _, b := range bits {
				if _, ok := b.(float64); ok && !known[b] {
					c.badf("%s: cell %s: bit %v has no name", name, k, b)
				}
			}
		}
	}
}

// CheckBLIF checks the grammar of a BLIF file as ReadBLIF does, that
// every cell is a gate Yosys knows or a model of the file whose ports it
// fits, and that every net that is read has one driver. It returns one
// line per problem.
func CheckBLIF(src []byte) []string {
	n, err := ReadBLIF(src)
	if err != nil {
		return []string{err.Error()}
	}
	c := checker{}
	for _, m := range n.Modules {
		if _, black := prop(m.Attrs, `\blackbox`); !black {
			c.nets(n, m)
		}
	}
	return c.probs
}

func (c *checker) nets(n *Netlist, m *Module) {
	const tri = -1
	drivers := map[rtl.SigBit]int{}
	drive := func(s rtl.Sig, count int) {
		for _, b := range s.Bits() {
			switch {
			case count == tri && drivers[b] <= 0:
				drivers[b] = tri
			case drivers[b] != 0:
				c.badf("%s: %s has two drivers", m.ID,
					BitName(m.Wires[b.Net].ID, m.Wires[b.Net].Width, b.Bit))
			default:
				drivers[b] = 1
			}
		}
	}
	var read []rtl.SigBit
	for i, w := range m.Wires {
		if w.Port == 0 {
			continue
		}
		s := whole(m, rtl.NetID(i))
		switch w.Dir {
		case rtl.In:
			drive(s, 1)
		case rtl.InOut:
			drive(s, tri)
		default:
			read = append(read, s.Bits()...)
		}
	}
	for _, x := range m.Conns {
		drive(x.L, 1)
	}
	for i := range m.Cells {
		x := &m.Cells[i]
		of := n.Module(x.Type)
		known := x.Type == "$lut" || strings.HasPrefix(x.Type, "$_")
		if of == nil && !known {
			c.badf("%s: no model %s", m.ID, plain(x.Type))
			continue
		}
		for _, p := range x.Ports {
			dir := p.Dir
			if of != nil {
				k := slices.IndexFunc(of.Wires, func(w Wire) bool {
					return w.ID == p.ID && w.Port > 0
				})
				if k < 0 || of.Wires[k].Width != p.Sig.Width() {
					c.badf("%s: a cell does not fit port %s of %s", m.ID,
						plain(p.ID), plain(x.Type))
					continue
				}
				dir = of.Wires[k].Dir
			}
			switch {
			case dir == rtl.InOut || x.Type == "$_TBUF_" && dir == rtl.Out:
				drive(p.Sig, tri)
			case dir == rtl.Out:
				drive(p.Sig, 1)
			default:
				read = append(read, p.Sig.Bits()...)
			}
		}
	}
	for _, b := range read {
		if drivers[b] == 0 {
			w := &m.Wires[b.Net]
			c.badf("%s: nothing drives %s", m.ID,
				BitName(plain(w.ID), w.Width, b.Bit))
			drivers[b] = 1
		}
	}
}

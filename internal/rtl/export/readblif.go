package export

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// maxCover bounds the inputs of a .names: its table has 2^n bits.
const maxCover = 16

// maxTables bounds the entries of all tables that one file may fill or
// visit (P7).
const maxTables = 1 << 27

// ReadBLIF reads BLIF with .names, .latch, .subckt, .gate, .blackbox
// and Yosys's .param, .attr and .cname. Names of the form q[0] to q[n]
// become one wire q. A .names becomes a $lut. Everything else is an
// error that names the line, which makes it the grammar check of BLIF.
//
// The formats sis and vis added, such as .exdc, .mv and .search, are
// not read.
func ReadBLIF(src []byte) (*Netlist, error) {
	r := blifReader{out: &Netlist{}, models: map[string]bool{}}
	text := string(src)
	for text != "" {
		var line strings.Builder
		start := r.at + 1
		for {
			s, rest, _ := strings.Cut(text, "\n")
			text = rest
			r.at++
			s = strings.TrimRight(uncomment(s), " \t\r")
			if !strings.HasSuffix(s, `\`) {
				line.WriteString(s)
				break
			}
			line.WriteString(s[:len(s)-1] + " ")
		}
		if err := r.line(line.String()); err != nil {
			return nil, fmt.Errorf("blif: line %d: %w", start, err)
		}
	}
	if r.m != nil {
		return nil, errors.New("blif: .model without .end")
	}
	return r.out, nil
}

// uncomment cuts what follows a # that is not in a string.
func uncomment(s string) string {
	quoted := false
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"':
			quoted = !quoted
		case '\\':
			if quoted {
				i++
			}
		case '#':
			if !quoted {
				return s[:i]
			}
		}
	}
	return s
}

type blifReader struct {
	out    *Netlist
	models map[string]bool
	at     int
	m      *blifModel
	// state is what continuation lines belong to: 'n' the cover of a
	// .names, 'c' the last cell, 0 nothing.
	state byte
	// work counts towards maxTables.
	work int
}

// blifModel collects a model by bit names; finish makes the wires.
type blifModel struct {
	id    string
	attrs []Prop
	ports []string // in order, without the bit numbers
	dir   map[string]rtl.Dir
	names []string // every name, in order of appearance
	seen  map[string]bool
	cells []blifCell
}

type blifCell struct {
	c     Cell
	ports []blifPort
	in    int // inputs of a .names
	table []byte
	phase byte
	init  string // of a .latch: 0, 1 or, if unknown, nothing
}

type blifPort struct{ formal, actual string }

func (r *blifReader) use(names ...string) {
	for _, n := range names {
		if !r.m.seen[n] {
			r.m.seen[n] = true
			r.m.names = append(r.m.names, n)
		}
	}
}

// base splits q[3] into q and 3.
func base(s string) (name string, bit int, ok bool) {
	i := strings.LastIndexByte(s, '[')
	if i < 1 || !strings.HasSuffix(s, "]") {
		return s, 0, false
	}
	n, err := strconv.Atoi(s[i+1 : len(s)-1])
	if err != nil || n < 0 || itoa(n) != s[i+1:len(s)-1] ||
		n >= rtl.MaxWidth {
		return s, 0, false
	}
	return s[:i], n, true
}

func (r *blifReader) line(s string) error {
	f := strings.Fields(s)
	if len(f) == 0 {
		return nil
	}
	if f[0][0] != '.' {
		return r.cover(f)
	}
	args := f[1:]
	if r.m == nil && f[0] != ".model" {
		return fmt.Errorf("%s outside a .model", f[0])
	}
	old := r.state
	r.state = 0
	switch f[0] {
	case ".model":
		if r.m != nil || len(args) != 1 {
			return errors.New("bad .model")
		}
		id := unplain(args[0])
		if len(id) < 2 || r.models[id] {
			return errors.New("bad or repeated name")
		}
		r.models[id] = true
		r.m = &blifModel{
			id: id, dir: map[string]rtl.Dir{}, seen: map[string]bool{},
		}
	case ".inputs", ".outputs":
		r.use(args...)
		for _, a := range args {
			dir := rtl.In
			if f[0] == ".outputs" {
				dir = rtl.Out
			}
			name, _, _ := base(a)
			if have, ok := r.m.dir[name]; !ok {
				r.m.ports = append(r.m.ports, name)
			} else if have != dir {
				dir = rtl.InOut
			}
			r.m.dir[name] = dir
		}
	case ".names":
		if len(args) == 0 || len(args) > maxCover+1 {
			return errors.New("bad number of nets")
		}
		r.use(args...)
		n := len(args) - 1
		if r.work += 1 << n; r.work > maxTables {
			return errors.New("the tables are too large")
		}
		c := blifCell{in: n, table: make([]byte, 1<<n)}
		c.c.Type, c.c.ID = "$lut", "$names$"+itoa(len(r.m.cells))
		for i, a := range args[:n] {
			c.ports = append(c.ports, blifPort{"A[" + itoa(i) + "]", a})
		}
		c.ports = append(c.ports, blifPort{"Y", args[n]})
		r.m.cells = append(r.m.cells, c)
		r.state = 'n'
	case ".latch":
		return r.latch(args)
	case ".subckt", ".gate":
		if len(args) == 0 {
			return errors.New("no cell type")
		}
		c := blifCell{}
		c.c.Type, c.c.ID = unplain(args[0]), "$cell$"+itoa(len(r.m.cells))
		if len(c.c.Type) < 2 {
			return errors.New("no cell type")
		}
		have := map[string]bool{}
		for _, a := range args[1:] {
			formal, actual, ok := strings.Cut(a, "=")
			if !ok || formal == "" || actual == "" || have[formal] {
				return fmt.Errorf("bad connection %q", a)
			}
			have[formal] = true
			r.use(actual)
			c.ports = append(c.ports, blifPort{formal, actual})
		}
		r.m.cells = append(r.m.cells, c)
		r.state = 'c'
	case ".param", ".attr":
		if old != 'c' || len(args) < 2 {
			return fmt.Errorf("%s without a cell or value", f[0])
		}
		r.state = 'c'
		c := &r.m.cells[len(r.m.cells)-1].c
		p := Prop{ID: `\` + args[0]}
		// The value is the rest of the line: a string may have blanks.
		_, rest, _ := strings.Cut(s, f[0])
		_, rest, _ = strings.Cut(rest, args[0])
		rest = strings.TrimSpace(rest)
		if rest[0] == '"' {
			t, n, err := unquote(rest)
			if err != nil || n != len(rest) {
				return errors.New("bad string")
			}
			p.Value = text(t)
		} else if v := rtl.Const(rest); v.Valid() {
			p.Value = bits(v)
		} else {
			return fmt.Errorf("bad value %q", rest)
		}
		if f[0] == ".attr" {
			c.Attrs = append(c.Attrs, p)
		} else {
			c.Params = append(c.Params, p)
		}
	case ".cname":
		if old == 0 || len(args) != 1 {
			return errors.New(".cname without a cell or name")
		}
		r.state = old
		r.m.cells[len(r.m.cells)-1].c.ID = unplain(args[0])
	case ".blackbox":
		r.m.attrs = append(r.m.attrs, Prop{`\blackbox`, num(1)})
	case ".end":
		m, err := r.m.finish()
		if err != nil {
			return err
		}
		r.out.Modules = append(r.out.Modules, m)
		r.m = nil
	default:
		return fmt.Errorf("unknown command %s", f[0])
	}
	return nil
}

// cover adds one line of a .names table.
func (r *blifReader) cover(f []string) error {
	if r.state != 'n' {
		return fmt.Errorf("unexpected %q", f[0])
	}
	c := &r.m.cells[len(r.m.cells)-1]
	in, out := "", f[len(f)-1]
	if len(f) == 2 {
		in = f[0]
	}
	if len(f) > 2 || len(in) != c.in || out != "0" && out != "1" {
		return errors.New("bad line of a table")
	}
	if c.phase == 0 {
		c.phase = out[0]
	} else if c.phase != out[0] {
		return errors.New("a table with both 0 and 1 outputs")
	}
	if r.work += len(c.table); r.work > maxTables {
		return errors.New("the tables are too large")
	}
	mask, want := 0, 0
	for i := range len(in) {
		switch in[i] {
		case '0':
			mask |= 1 << i
		case '1':
			mask |= 1 << i
			want |= 1 << i
		case '-':
		default:
			return errors.New("bad line of a table")
		}
	}
	for i := range c.table {
		if i&mask == want {
			c.table[i] = 1
		}
	}
	return nil
}

// latch reads .latch D Q [TYPE CLOCK] [INIT].
func (r *blifReader) latch(args []string) error {
	init := ""
	switch len(args) {
	case 3, 5:
		init = args[len(args)-1]
		args = args[:len(args)-1]
	case 2, 4:
	default:
		return errors.New("bad .latch")
	}
	if !slices.Contains([]string{"", "0", "1", "2", "3"}, init) {
		return fmt.Errorf("bad power-up value %q", init)
	}
	if len(args) != 4 {
		return errors.New("a .latch without a clock")
	}
	typ, clk := map[string]string{
		"re": "$_DFF_P_", "fe": "$_DFF_N_",
		"ah": "$_DLATCH_P_", "al": "$_DLATCH_N_",
	}[args[2]], "C"
	if typ == "" {
		return fmt.Errorf("bad kind of latch %q", args[2])
	}
	if args[2][0] == 'a' {
		clk = "E"
	}
	r.use(args[0], args[1], args[3])
	c := blifCell{ports: []blifPort{
		{"D", args[0]}, {clk, args[3]}, {"Q", args[1]},
	}}
	c.c.Type, c.c.ID = typ, "$latch$"+itoa(len(r.m.cells))
	if init == "0" || init == "1" {
		c.init = init
	}
	r.m.cells = append(r.m.cells, c)
	r.state = 'c'
	return nil
}

func (m *blifModel) finish() (*Module, error) {
	out := &Module{ID: m.id, Attrs: m.attrs, Wires: make([]Wire, 1)}
	// A name is a vector if all its bits are used and it is no net of
	// its own.
	width := map[string]int{}
	count := map[string]int{}
	for _, n := range m.names {
		if b, i, ok := base(n); ok {
			width[b] = max(width[b], i+1)
			count[b]++
		}
	}
	at := map[string]rtl.SigBit{}
	wire := map[string]rtl.NetID{}
	add := func(name string, w int) rtl.NetID {
		if id, ok := wire[name]; ok {
			return id
		}
		id := rtl.NetID(len(out.Wires))
		wire[name] = id
		out.Wires = append(out.Wires, Wire{ID: unplain(name), Width: w})
		return id
	}
	for _, n := range m.names {
		b, i, ok := base(n)
		if ok && count[b] == width[b] && !m.seen[b] {
			at[n] = rtl.SigBit{Net: add(b, width[b]), Bit: i}
		} else {
			at[n] = rtl.SigBit{Net: add(n, 1)}
		}
	}
	for i, p := range m.ports {
		id, ok := wire[p]
		if !ok {
			return nil, fmt.Errorf("not all bits of port %s are there", p)
		}
		out.Wires[id].Port, out.Wires[id].Dir = i+1, m.dir[p]
	}
	inits := map[rtl.NetID][]byte{}
	for i := range m.cells {
		c := &m.cells[i]
		if c.table != nil {
			t := make([]byte, len(c.table))
			for k, v := range c.table {
				if c.phase == '0' {
					v ^= 1
				}
				t[len(t)-1-k] = '0' + v
			}
			if c.in == 0 {
				out.Conns = append(out.Conns, Connect{
					rtl.FromBits([]rtl.SigBit{at[c.ports[0].actual]}),
					rtl.C(rtl.Const(t)),
				})
				continue
			}
			c.c.Params = []Prop{
				{`\LUT`, bits(rtl.Const(t))}, {`\WIDTH`, num(c.in)},
			}
		}
		if c.init != "" {
			q := at[c.ports[len(c.ports)-1].actual]
			if inits[q.Net] == nil {
				inits[q.Net] = []byte(
					rtl.Fill(out.Wires[q.Net].Width, rtl.X))
			}
			w := inits[q.Net]
			w[len(w)-1-q.Bit] = c.init[0]
		}
		if err := c.connect(at); err != nil {
			return nil, err
		}
		out.Cells = append(out.Cells, c.c)
	}
	for id := range out.Wires {
		if v := inits[rtl.NetID(id)]; v != nil {
			out.Wires[id].Attrs = []Prop{{`\init`, bits(rtl.Const(v))}}
		}
	}
	return out, nil
}

// connect groups the ports A[0], A[1], … of a cell.
func (c *blifCell) connect(at map[string]rtl.SigBit) error {
	bits := map[string]map[int]rtl.SigBit{}
	var order []string
	for _, p := range c.ports {
		name, i, ok := base(p.formal)
		if !ok {
			name = p.formal
		}
		if bits[name] == nil {
			bits[name] = map[int]rtl.SigBit{}
			order = append(order, name)
		}
		if _, twice := bits[name][i]; twice {
			return fmt.Errorf("cell %s: %s is connected twice", c.c.ID,
				p.formal)
		}
		bits[name][i] = at[p.actual]
	}
	slices.Sort(order)
	for _, name := range order {
		s := make([]rtl.SigBit, len(bits[name]))
		for i := range s {
			b, ok := bits[name][i]
			if !ok {
				return fmt.Errorf("cell %s: not all bits of port %s are "+
					"connected", c.c.ID, name)
			}
			s[i] = b
		}
		p := PortConn{ID: unplain(name), Sig: rtl.FromBits(s)}
		if c.c.Type[0] == '$' {
			p.Dir, p.HasDir = internalDir(c.c.Type, p.ID), true
		}
		c.c.Ports = append(c.c.Ports, p)
	}
	return nil
}

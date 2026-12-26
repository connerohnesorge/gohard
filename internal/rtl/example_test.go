package rtl_test

import (
	"bytes"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/span"
)

var update = flag.Bool("update", false, "rewrite the goldens")

// example is one of the designs of testdata, built by hand from its
// VHDL: what synthesis elaboration is expected to produce.
type example struct {
	d    *rtl.Design
	b    *rtl.Builder
	text string
}

func newExample(t testing.TB, name string) *example {
	t.Helper()
	file := name + ".vhd"
	text, err := os.ReadFile(filepath.Join("testdata", file))
	if err != nil {
		t.Fatal(err)
	}
	m := rtl.NewModule(rtl.ModuleName("work", name, "rtl", nil))
	m.Library, m.Entity, m.Arch = "work", name, "rtl"
	d := &rtl.Design{Top: m.Name, Modules: []*rtl.Module{m}}
	d.AddFile("rtl/"+file, "")
	d.Types = []rtl.Type{
		{Name: "ieee.std_logic_1164.std_logic", Width: 1},
	}
	e := &example{d: d, text: string(text)}
	e.b = rtl.NewBuilder(d, m)
	m.Srcs = e.at("entity " + name + " is")
	return e
}

// at returns the origin of the first occurrence of s.
func (e *example) at(s string) []rtl.Span {
	i := strings.Index(e.text, s)
	if i < 0 {
		panic("not in the example: " + s)
	}
	return []rtl.Span{{File: 1, Start: i, End: i + len(s)}}
}

func (e *example) port(name string, dir rtl.Dir, width int) rtl.NetID {
	i := strings.Index(e.text, "port (")
	i += strings.Index(e.text[i:], " "+name+" ") + 1
	e.b.Srcs = []rtl.Span{{File: 1, Start: i, End: i + len(name)}}
	id := e.b.Port(name, dir, width)
	n := e.b.M.Net(id)
	n.Type = "ieee.std_logic_1164.std_logic"
	if width > 1 {
		n.Type = "ieee.std_logic_1164.std_logic_vector(" +
			string(rune('0'+width-1)) + " downto 0)"
		if e.d.Type(n.Type) == nil {
			e.d.Types = append(e.d.Types, rtl.Type{
				Name: n.Type, Kind: rtl.ArrayType, Width: width,
				Left: int64(width - 1), Downto: true,
				Elem: "ieee.std_logic_1164.std_logic",
			})
		}
	}
	return id
}

func counter(t testing.TB) *rtl.Design {
	t.Helper()

	e := newExample(t, "counter")
	b, m := e.b, e.b.M
	clk := m.Sig(e.port("clk", rtl.In, 1))
	rstN := m.Sig(e.port("rst_n", rtl.In, 1))
	en := m.Sig(e.port("en", rtl.In, 1))
	count := e.port("count", rtl.Out, 4)

	b.Srcs = e.at("signal q : unsigned(3 downto 0) := \"0000\"")
	q := b.Net("q", 4)
	b.Srcs = e.at("count <= std_logic_vector(q)")
	b.Assign(count, m.Sig(q))

	b.Scope, b.Hint = "p_count", "q"
	b.Srcs = e.at("q + 1")
	next := b.Add(m.Sig(q), rtl.C("0001"))
	b.Srcs = e.at("q <= q + 1")
	ff := b.Dff(q, rtl.Reg{
		Clock: clk, D: next, En: en,
		Reset: rtl.ResetAsync, Rst: rstN, RstLow: true, Value: "0000",
		Init: "0000", InitFrom: rtl.InitReset,
	})
	m.Notes = append(m.Notes, rtl.Note{
		Kind:    "counter",
		Subject: m.Cell(ff).Name,
		Meta: rtl.Meta{
			Srcs:  b.Srcs,
			Attrs: []rtl.Attr{{Key: "step", Value: "1"}},
		},
	})
	return e.d
}

func fsm(t testing.TB) *rtl.Design {
	t.Helper()

	e := newExample(t, "fsm")
	b, m := e.b, e.b.M
	clk := m.Sig(e.port("clk", rtl.In, 1))
	rst := m.Sig(e.port("rst", rtl.In, 1))
	goIn := m.Sig(e.port("go", rtl.In, 1))
	stop := m.Sig(e.port("stop", rtl.In, 1))
	busy := e.port("busy", rtl.Out, 1)

	e.d.Types = append(e.d.Types, rtl.Type{
		Name: "work.fsm(rtl).state_t", Kind: rtl.EnumType, Width: 2,
		Literals: []rtl.Literal{
			{
				Name: "idle",
				Code: "00",
			},
			{Name: "run", Code: "01"},
			{Name: "done", Code: "10"},
		},
	})
	b.Srcs = e.at("signal state : state_t")
	state := b.Net("state", 2)
	m.Net(state).Type = "work.fsm(rtl).state_t"
	st := m.Sig(state)

	b.Hint, b.Srcs = "busy", e.at("state = run")
	b.Assign(busy, b.Eq(st, rtl.C("01")))

	b.Scope, b.Hint = "p_state", "state"
	b.Srcs = e.at("when idle =>")
	isIdle := b.Eq(st, rtl.C("00"))
	b.Srcs = e.at("when run =>")
	isRun := b.Eq(st, rtl.C("01"))
	b.Srcs = e.at("when done =>")
	isDone := b.Eq(st, rtl.C("10"))
	b.Srcs = e.at("if go = '1' then")
	fromIdle := b.Mux(goIn, rtl.C("01"), st)
	b.Srcs = e.at("if stop = '1' then")
	fromRun := b.Mux(stop, rtl.C("10"), st)
	b.Srcs = e.at("case state is")
	next := b.Pmux(rtl.C("xx"),
		[]rtl.Sig{isIdle, isRun, isDone},
		[]rtl.Sig{fromIdle, fromRun, rtl.C("00")})
	b.Srcs = append(e.at("state <= idle"), e.at("state <= run")...)
	b.Srcs = append(b.Srcs, e.at("state <= done")...)
	b.Dff(state, rtl.Reg{
		Clock: clk, D: next, Reset: rtl.ResetSync, Rst: rst, Value: "00",
		Init: "00", InitFrom: rtl.InitReset,
	})
	m.Notes = append(m.Notes, rtl.Note{
		Kind: "fsm", Subject: "state",
		Meta: rtl.Meta{
			Srcs: e.at("type state_t is (idle, run, done)"),
			Attrs: []rtl.Attr{
				{
					Key:   "encoding",
					Value: "binary",
				},
				{Key: "reset", Value: "idle"},
				{Key: "states", Value: "3"},
			},
		},
	})
	return e.d
}

func ram(t testing.TB) *rtl.Design {
	t.Helper()

	e := newExample(t, "ram")
	b, m := e.b, e.b.M
	clk := m.Sig(e.port("clk", rtl.In, 1))
	we := m.Sig(e.port("we", rtl.In, 1))
	addr := m.Sig(e.port("addr", rtl.In, 4))
	din := m.Sig(e.port("din", rtl.In, 8))
	dout := e.port("dout", rtl.Out, 8)

	b.Scope = "p_mem"
	b.Srcs = e.at("signal mem : mem_t")
	b.Memory("mem", rtl.Memory{
		Depth: 16, Width: 8,
		Reads: []rtl.ReadPort{{
			Addr: addr, Data: dout, Clock: clk,
			Collide: []rtl.Collision{rtl.ReadOld},
			Srcs:    e.at("dout <= mem(to_integer(unsigned(addr)))"),
		}},
		Writes: []rtl.WritePort{{
			Addr: addr, Data: din, En: rtl.Repeat(we, 8), Clock: clk,
			Srcs: e.at("mem(to_integer(unsigned(addr))) <= din"),
		}},
	})
	return e.d
}

var examples = []struct {
	name  string
	build func(testing.TB) *rtl.Design
}{{"counter", counter}, {"fsm", fsm}, {"ram", ram}}

// TestExamples checks the examples of docs/rtl-ir.md: the builder gives
// the committed canonical text, which is valid and round-trips.
func TestExamples(t *testing.T) {
	for _, x := range examples {
		t.Run(x.name, func(t *testing.T) {
			d := x.build(t)
			if err := rtl.Validate(d); err != nil {
				t.Fatal(err)
			}
			got := rtl.Encode(d)
			file := filepath.Join("testdata", x.name+".rtl")
			if *update {
				if err := os.WriteFile(file, got, 0o644); err != nil {
					t.Fatal(err)
				}
			}
			want, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Fatalf("got:\n%s", got)
			}
			back, err := rtl.Decode(got)
			if err != nil {
				t.Fatal(err)
			}
			if err := rtl.Validate(back); err != nil {
				t.Fatal(err)
			}
			if back.Hash() != d.Hash() {
				t.Fatal("hash changed in the round trip")
			}
			if l := back.Modules[0].Loops(); len(l) != 0 {
				t.Fatalf("loops: %v", l)
			}
		})
	}
}

// TestExampleSrc checks origins against the VHDL text.
func TestExampleSrc(t *testing.T) {
	e := newExample(t, "counter")
	d := counter(t)
	x := span.NewIndex([]byte(e.text))
	texts := func(span.FileID) *span.Index { return x }
	m := d.Modules[0]
	c := m.Cell(m.FindCell("$add$q"))
	if got, want := d.Src(c.Srcs, texts),
		"rtl/counter.vhd:25.14-25.19"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}

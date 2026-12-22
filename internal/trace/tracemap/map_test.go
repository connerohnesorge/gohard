package tracemap

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

const sample = `gohard-map 1
only
scope top tb.dut
clock clk tb.dut.clk falling
edge top.rst
name top.state tb.dut.state code 01 idle code 10 run
name top.q_1 tb.dut.q slice 1 to 1 approx
init "top.\\a b\\" tb.dut.r
`

// TestParse: a map file round-trips, comments and case do not matter,
// and paths move by the longest scope.
func TestParse(t *testing.T) {
	m, err := Parse([]byte(sample))
	if err != nil {
		t.Fatal(err)
	}
	if got := string(m.Encode()); got != sample {
		t.Errorf("got\n%swant\n%s", got, sample)
	}
	if !m.Only || len(m.Names) != 3 || !m.Names[2].Init ||
		!m.Clocks[0].Falling || !m.Names[1].Approx {
		t.Errorf("%+v", m)
	}
	x, err := Parse([]byte("gohard-map 1\r\n\n# note\r\n" +
		"scope TB.U1 Top\nscope tb.u1.Core core\n"))
	if err != nil {
		t.Fatal(err)
	}
	for from, to := range map[string]string{
		"tb.u1": "top", "tb.u1.a": "top.a", "tb.u10.a": "tb.u10.a",
		"tb.u1.core.b": "core.b", "tb": "tb",
	} {
		if got := x.Path(from); got != to {
			t.Errorf("Path(%s) = %s, want %s", from, got, to)
		}
	}
	if got := x.Reverse().Path("core.b"); got != "tb.u1.core.b" {
		t.Errorf("reverse: %s", got)
	}
	if got := (*Map)(nil).Path("a.b"); got != "a.b" {
		t.Errorf("nil map: %s", got)
	}
	if got := Canon(`TB.\Ab.C\.Q`); got != `tb.\Ab.C\.q` {
		t.Errorf("Canon: %s", got)
	}
}

func TestParseErrors(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"", "first line"},
		{"gohard-map 2\n", "first line"},
		{"gohard-map 1\nscope a\n", "line 2: scope needs 2 paths"},
		{"gohard-map 1\nscope a b\nscope A c\n", "mapped twice"},
		{"gohard-map 1\nname a\n", "line 2"},
		{"gohard-map 1\nname a b slice 1 by 2\n", "line 2"},
		{"gohard-map 1\nname a b code 0 x code 0 y\n", "two codes"},
		{"gohard-map 1\nclock a\n", "clock needs"},
		{"gohard-map 1\nclock a b rising\n", "clock needs"},
		{"gohard-map 1\nedge \"\"\n", "an empty path"},
		{"gohard-map 1\nonly you\n", "no arguments"},
		{"gohard-map 1\n\nfoo\n", `line 3: unknown record "foo"`},
		{"gohard-map 1\nedge \"a\n", "line 2"},
	} {
		_, err := Parse([]byte(c.in))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%q: err = %v, want %q", c.in, err, c.want)
		}
	}
}

// FuzzParse: Parse never panics, and what it accepts round-trips.
func FuzzParse(f *testing.F) {
	f.Add([]byte(sample))
	f.Add([]byte("gohard-map 1\nname a b slice 3 downto 0\n"))
	f.Fuzz(func(t *testing.T, data []byte) {
		m, err := Parse(data)
		if err != nil {
			return
		}
		enc := m.Encode()
		n, err := Parse(enc)
		if err != nil {
			t.Fatalf("%v in\n%s", err, enc)
		}
		if !reflect.DeepEqual(m, n) || !bytes.Equal(enc, n.Encode()) {
			t.Fatalf("not the same:\n%s", enc)
		}
	})
}

// decls has a signal of every kind of type.
func decls(t testing.TB) *trace.Trace {
	t.Helper()
	x, err := trace.Decode([]byte(`gohard-trace 1
testbench t
end 0
type bit enum '0' '1'
type bit_vector array bit
type boolean enum false true
type byte integer 0 255
type bytes array byte
type char enum '0' '1' 'a'
type enc enum idle run done
type hue enum red green
type natural integer 0 2147483647
type real real
type signed_t integer -8 7
type std_logic logic
type std_logic_vector array std_logic
type tri enum idle run
signal b bit signal
signal bo boolean signal
signal by byte signal
signal bys bytes signal 0 to 1
signal c char signal
signal e enc signal
signal h hue signal
signal l std_logic signal
signal n natural signal
signal r real signal
signal s signed_t signal
signal t tri signal
signal v std_logic_vector signal 3 downto 0
signal v2 std_logic_vector signal 0 to 1
signal vb bit_vector signal 0 to 3
0 0 b '0' -
0 0 bo false -
0 0 by 0 -
0 0 bys [ 0 0 ] -
0 0 c '0' -
0 0 e idle -
0 0 h red -
0 0 l U -
0 0 n 0 -
0 0 r 0 -
0 0 s 0 -
0 0 t idle -
0 0 v UUUU -
0 0 v2 UU -
0 0 vb [ '0' '0' '0' '0' ] -
`))
	if err != nil {
		t.Fatal(err)
	}
	return x
}

func conv(t testing.TB, d *trace.Trace, from, to string,
	m *trace.NameMap,
) (*Conv, *trace.Type, *trace.Type, error) {
	t.Helper()
	i, ok1 := d.Lookup(from)
	k, ok2 := d.Lookup(to)
	if !ok1 || !ok2 {
		t.Fatalf("no %s or %s", from, to)
	}
	c, err := NewConv(d, i, d, k, m)
	return c, d.SignalType(i), d.SignalType(k), err
}

func TestConv(t *testing.T) {
	d := decls(t)
	fsm := &trace.NameMap{Codes: []trace.Code{{Value: "0001", RTL: "idle"},
		{Value: "0010", RTL: "run"}}}
	hi := &trace.NameMap{Sliced: true, Left: 3, Right: 2, Downto: true}
	for _, c := range []struct {
		from, to string
		m        *trace.NameMap
		in, out  string // out "" for a value the target lacks
	}{
		{"b", "l", nil, "'1'", "1"},
		{"l", "b", nil, "H", "'1'"},
		{"l", "b", nil, "X", ""},
		{"l", "b", nil, "Z", ""},
		{"bo", "l", nil, "true", "1"},
		{"l", "bo", nil, "0", "false"},
		{"l", "l", nil, "W", "W"},
		{"v", "vb", nil, "10L1", "[ '1' '0' '0' '1' ]"},
		{"v", "by", nil, "1010", "10"},
		{"v", "by", nil, "10-0", ""},
		{"v", "s", nil, "1010", "-6"},
		{"s", "v", nil, "-6", "1010"},
		{"by", "v", nil, "15", "1111"},
		{"by", "v", nil, "16", ""},
		{"v2", "e", nil, "10", "done"},
		{"v2", "e", nil, "11", ""},
		{"e", "v2", nil, "run", "01"},
		{"t", "l", nil, "run", "1"},
		{"t", "e", nil, "run", "run"},
		{"e", "t", nil, "done", ""},
		{"n", "by", nil, "256", ""},
		{"n", "by", nil, "255", "255"},
		{"r", "r", nil, "-1.5", "-1.5"},
		{"bys", "bys", nil, "[ 1 2 ]", "[ 1 2 ]"},
		{"v", "e", fsm, "0010", "run"},
		{"v", "e", fsm, "1000", ""},
		{"v2", "v", hi, "Z1", "Z1"},
		{"v", "vb", nil, "~", "~"},
	} {
		name := c.from + " " + c.in + " to " + c.to
		x, ft, tt, err := conv(t, d, c.from, c.to, c.m)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		v, err := d.ParseValue(ft, c.in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		w, ok := x.Value(v)
		got := ""
		if ok {
			got = d.FormatValue(tt, w)
		}
		if got != c.out {
			t.Errorf("%s = %q, want %q", name, got, c.out)
		}
	}
}

func TestConvErrors(t *testing.T) {
	d := decls(t)
	code := func(v, rtl string) *trace.NameMap {
		return &trace.NameMap{Codes: []trace.Code{{Value: v, RTL: rtl}}}
	}
	for _, c := range []struct {
		from, to string
		m        *trace.NameMap
		want     string
	}{
		{"v", "v2", nil, "4 elements"},
		{"r", "n", nil, "a real"},
		{"e", "h", nil, "no hue"},
		{"v", "e", nil, "no enc"},
		{"bys", "by", nil, "2 elements"},
		{"v", "bys", nil, "no bytes"},
		{"l", "l", &trace.NameMap{Sliced: true}, "no elements"},
		{"v2", "v", &trace.NameMap{Sliced: true, Left: 4, Right: 3,
			Downto: true}, "outside the range"},
		{"v2", "v", &trace.NameMap{Sliced: true, Left: 0, Right: 1},
			"outside the range"},
		{"v", "e", code("01", "idle"), "code 01"},
		{"v", "e", code("0101", "blue"), "blue is not a value"},
	} {
		_, _, _, err := conv(t, d, c.from, c.to, c.m)
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s to %s: err = %v, want %q", c.from, c.to, err,
				c.want)
		}
	}
}

// FuzzConv: a conversion never panics and gives a value of the target,
// and the one back returns the bits it came from.
func FuzzConv(f *testing.F) {
	f.Add(uint8(12), uint8(2), "1010")
	f.Add(uint8(2), uint8(12), "9")
	f.Add(uint8(10), uint8(12), "-8")
	d := decls(f)
	f.Fuzz(func(t *testing.T, a, b uint8, text string) {
		i, k := int(a)%len(d.Signals), int(b)%len(d.Signals)
		v, err := d.ParseValue(d.SignalType(i), text)
		if err != nil {
			return
		}
		if v.Observed() && d.SignalType(i).Kind == trace.Array &&
			len(v.Elems) != d.Signals[i].Len() {
			return
		}
		if same, err := NewConv(d, i, d, i, nil); err != nil {
			t.Fatal(err)
		} else if _, ok := same.Value(v); !ok {
			return // out of the range of its type
		}
		c, err := NewConv(d, i, d, k, nil)
		if err != nil {
			return
		}
		w, ok := c.Value(v)
		if !ok {
			return
		}
		s := d.FormatValue(d.SignalType(k), w)
		if _, err := d.ParseValue(d.SignalType(k), s); err != nil {
			t.Fatalf("%s gives %s: %v", text, s, err)
		}
		r, err := NewConv(d, k, d, i, nil)
		if err != nil {
			t.Fatalf("no way back: %v", err)
		}
		if u, ok := r.Value(w); !ok || !u.Equal(v) &&
			BitsOf(d.SignalType(i), d.ElemType(d.SignalType(i))) !=
				trace.LogicChars {
			t.Fatalf("%s gives %s, which gives %v", text, s, u)
		}
	})
}

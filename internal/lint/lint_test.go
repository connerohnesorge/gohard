package lint

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

// allOn is every rule on as a warning.
var allOn = config.Lint{UnusedSignal: "warning", SensitivityList: "warning",
	Latch: "warning", ClockEdgeStyle: "warning"}

// analyze analyzes files (path to text) in path order and fails on any
// analysis diagnostic: lint findings must come from legal VHDL.
func analyze(t *testing.T, files map[string]string) *sema.Result {
	t.Helper()
	var srcs []sema.Source
	for _, p := range slices.Sorted(maps.Keys(files)) {
		srcs = append(srcs, sema.Source{Path: p, Text: []byte(files[p])})
	}
	r := sema.Analyze(sema.Input{Files: srcs, Config: config.Defaults()})
	for _, d := range r.Diagnostics {
		t.Fatalf("analysis: %s", show(d))
	}
	return r
}

func show(d diag.Diagnostic) string {
	return fmt.Sprintf("%s:%d:%d: %s: %s", d.Path, d.Line, d.Col, d.Code,
		d.Message)
}

func shows(ds []diag.Diagnostic) []string {
	var out []string
	for _, d := range ds {
		out = append(out, show(d))
	}
	slices.Sort(out)
	return out
}

// lintCase is one design (a.vhd) and the findings every rule gives on
// it, as "a.vhd:LINE:COL: CODE: MESSAGE".
type lintCase struct {
	name string
	src  string
	want []string
}

func runCases(t *testing.T, cases []lintCase) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := analyze(t, map[string]string{"a.vhd": c.src})
			got := shows(Check(r, allOn))
			want := slices.Clone(c.want)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("got\n\t%s\nwant\n\t%s",
					strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
			}
		})
	}
}

const header = "library ieee; use ieee.std_logic_1164.all;\n"

// TestPortModes: lint/unused-signal on ports of every mode.
func TestPortModes(t *testing.T) {
	runCases(t, []lintCase{{
		name: "each mode used",
		src: header + `entity e is
  port (i : in std_logic; o : out std_logic; io : inout std_logic;
        b : buffer std_logic; l : linkage std_logic; d : std_logic);
end;
architecture a of e is
begin
  o <= i and d;
  b <= io;
end;
`,
	}, {
		name: "each mode unused",
		src: header + `entity e is
  port (i : in std_logic; o : out std_logic; io : inout std_logic;
        b : buffer std_logic; l : linkage std_logic; d : std_logic);
end;
architecture a of e is
begin
end;
`,
		want: []string{
			"a.vhd:3:9: lint/unused-signal: port i is never read",
			"a.vhd:3:27: lint/unused-signal: port o is never assigned",
			"a.vhd:3:46: lint/unused-signal: port io is never used",
			"a.vhd:4:9: lint/unused-signal: port b is never used",
			// d has the default mode in; linkage ports are never
			// reported.
			"a.vhd:4:54: lint/unused-signal: port d is never read",
		},
	}, {
		// An inout or buffer port that is only read or only written
		// is used.
		name: "inout and buffer one way",
		src: header + `entity e is
  port (io1, io2 : inout std_logic; b1, b2 : buffer std_logic;
        o : out std_logic);
end;
architecture a of e is
begin
  o <= io1 and b1;
  io2 <= '0';
  b2 <= '1';
end;
`,
	}, {
		// A port read in the entity's own statement part, or in only
		// one of two architectures, is read; an entity without an
		// architecture has nothing that could read its ports.
		name: "entity statements and architectures",
		src: header + `entity e is
  port (i, j : in std_logic; o : out std_logic);
begin
  assert i = '0' or i = '1';
end;
architecture a1 of e is
begin
  o <= j;
end;
architecture a2 of e is
begin
  o <= '0';
end;
` + header + `entity bare is
  port (x : in std_logic; y : out std_logic);
end;
`,
	}, {
		// Ports connected in a port map count as read and written,
		// whatever the formal's mode.
		name: "port map",
		src: header + `entity sub is port (x : in std_logic; y : out std_logic); end;
architecture a of sub is begin y <= x; end;
` + header + `entity e is port (i : in std_logic; o : out std_logic); end;
architecture a of e is
begin
  u : entity work.sub port map (x => i, y => o);
end;
`,
	}})
}

// TestPortModesLatchSensitivity: lint/latch reports ports of mode out,
// inout and buffer written on some paths, and lint/sensitivity-list
// reports ports of mode in, inout and buffer read but not listed.
func TestPortModesLatchSensitivity(t *testing.T) {
	runCases(t, []lintCase{{
		name: "latch",
		src: header + `entity e is
  port (en, d : in std_logic; o : out std_logic; io : inout std_logic;
        b : buffer std_logic);
end;
architecture a of e is
begin
  p : process (en, d) begin
    if en = '1' then
      o <= d;
      io <= d;
      b <= d;
    end if;
  end process;
end;
`,
		want: []string{
			"a.vhd:10:7: lint/latch: o is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:11:7: lint/latch: io is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:12:7: lint/latch: b is not assigned on every path " +
				"through the process, so it infers a latch",
		},
	}, {
		name: "sensitivity",
		src: header + `entity e is
  port (i : in std_logic; io : inout std_logic; b : buffer std_logic;
        y : out std_logic);
end;
architecture a of e is
begin
  p : process (i) begin
    y <= i and io and b;
  end process;
end;
`,
		want: []string{
			"a.vhd:9:16: lint/sensitivity-list: io is read in the " +
				"process but is not in its sensitivity list",
			"a.vhd:9:23: lint/sensitivity-list: b is read in the " +
				"process but is not in its sensitivity list",
		},
	}, {
		name: "all listed",
		src: header + `entity e is
  port (i : in std_logic; io : inout std_logic; b : buffer std_logic;
        y : out std_logic);
end;
architecture a of e is
begin
  p : process (i, io, b) begin
    y <= i and io and b;
  end process;
end;
`,
	}})
}

// TestGenerates: signals declared in generates, and processes inside
// them, are checked like any other.
func TestGenerates(t *testing.T) {
	runCases(t, []lintCase{{
		name: "for and if generate",
		src: header + `entity e is
  generic (N : positive := 4; USE_B : boolean := true);
  port (a, b, en : in std_logic; y : out std_logic_vector(N - 1 downto 0);
        z : out std_logic);
end;
architecture a of e is
begin
  g : for k in 0 to N - 1 generate
    signal s, dead : std_logic;
  begin
    s <= a xor b;
    p : process (s, en) begin
      if en = '1' then
        y(k) <= s;
      end if;
    end process;
  end generate;
  gb : if USE_B generate
    signal t : std_logic;
  begin
    t <= b;
    q : process (en) begin
      z <= t and en;
    end process;
  end generate;
  gn : if not USE_B generate
  begin
    z <= a;
  end generate;
end;
`,
		want: []string{
			"a.vhd:10:15: lint/unused-signal: signal dead is never used",
			"a.vhd:15:9: lint/latch: y is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:24:12: lint/sensitivity-list: t is read in the " +
				"process but is not in its sensitivity list",
		},
	}, {
		// A generate parameter and a generic are constants: reading
		// them needs no sensitivity, and an if on a generic picks the
		// same path every time, so it infers no latch.
		name: "static conditions",
		src: header + `entity e is
  generic (MODE : natural := 0; FAST : boolean := false);
  port (a, b : in std_logic; y, z : out std_logic_vector(1 downto 0));
end;
architecture a of e is
begin
  g : for k in 0 to 1 generate
    p : process (a, b) begin
      if FAST then
        y(k) <= a;
      elsif k = 1 then
        y(k) <= b;
      end if;
      case MODE is
        when 0 => z(k) <= a;
        when others => null;
      end case;
    end process;
  end generate;
end;
`,
	}})
}

// TestRecords: an element of a record is the record for every rule.
func TestRecords(t *testing.T) {
	runCases(t, []lintCase{{
		name: "fields",
		src: header + `entity e is
  port (a, b, en : in std_logic; y : out std_logic);
end;
architecture a of e is
  type pair is record x, w : std_logic; end record;
  signal r, q, unread : pair;
begin
  -- r.w is written only under en: the whole record counts as
  -- assigned on every path once r.x is, so no latch.
  p1 : process (a, b, en) begin
    r.x <= a;
    if en = '1' then
      r.w <= b;
    end if;
  end process;
  -- Listing q covers reads of its fields; reading a field of r that
  -- the list does not name is a finding for r.
  p2 : process (q) begin
    y <= q.x or r.w;
  end process;
  q <= (x => a, w => b);
  unread.x <= a;
end;
`,
		want: []string{
			"a.vhd:20:17: lint/sensitivity-list: r is read in the " +
				"process but is not in its sensitivity list",
			"a.vhd:7:16: lint/unused-signal: signal unread is never read",
		},
	}, {
		// The sensitivity list, like the other rules, works on whole
		// signals: listing one field of r covers reads of every field.
		// A process that lists r.x and reads r.w misses events on
		// r.w, but the rule stays silent rather than track fields.
		name: "one field listed",
		src: header + `entity e is
  port (a, b : in std_logic; y : out std_logic);
end;
architecture a of e is
  type pair is record x, w : std_logic; end record;
  signal r : pair;
begin
  r <= (x => a, w => b);
  p : process (r.x) begin
    y <= r.w;
  end process;
end;
`,
	}, {
		// A name read in the index of a target is a read, not a write.
		name: "index of a target",
		src: header + `entity e is port (a : in std_logic; y : out std_logic); end;
architecture a of e is
  type rec is record i : natural range 0 to 1; end record;
  signal sel : rec;
  signal v : std_logic_vector(0 to 1);
begin
  v(sel.i) <= a;
  y <= v(0);
end;
`,
		want: []string{
			"a.vhd:5:10: lint/unused-signal: signal sel is never assigned",
		},
	}})
}

// TestAggregateTargets: a name in an aggregate target is written, not
// read.
func TestAggregateTargets(t *testing.T) {
	runCases(t, []lintCase{{
		name: "written",
		src: header + `entity e is
  port (a, b : in std_logic; d : in std_logic_vector(1 downto 0);
    y : out std_logic; z, w : out std_logic);
end;
architecture a of e is
  type pair is record l, r : std_logic; end record;
  signal hi, lo, l1, r1, p, q, unread, never : std_logic;
begin
  (hi, lo) <= d;
  (l => l1, r => r1) <= pair'(a, b);
  proc : process (a, b) begin
    (p, q) <= std_logic_vector'(a, b);
  end process;
  (1 => z, 0 => unread) <= d;
  y <= hi xor lo xor l1 xor r1 xor p xor q xor never;
end;
`,
		want: []string{
			"a.vhd:4:27: lint/unused-signal: port w is never assigned",
			"a.vhd:8:32: lint/unused-signal: signal unread is never read",
			"a.vhd:8:40: lint/unused-signal: signal never is never " +
				"assigned",
		},
	}, {
		name: "latch",
		src: header + `entity e is
  port (en : in std_logic; d : in std_logic_vector(1 downto 0);
    y : out std_logic);
end;
architecture a of e is
  signal hi, lo : std_logic;
begin
  p : process (en, d) begin
    if en = '1' then
      (hi, lo) <= d;
    end if;
  end process;
  y <= hi xor lo;
end;
`,
		want: []string{
			"a.vhd:11:12: lint/latch: lo is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:11:8: lint/latch: hi is not assigned on every path " +
				"through the process, so it infers a latch",
		},
	}})
}

// TestAliases: a read or write through an alias is one of its object,
// and an alias declaration alone uses nothing.
func TestAliases(t *testing.T) {
	runCases(t, []lintCase{{
		name: "unused-signal",
		src: header + `entity e is
  port (i, v : in std_logic; o, o2, o3 : out std_logic);
end;
architecture a of e is
  type pair is record x, w : std_logic; end record;
  signal s, never, only_aliased : std_logic;
  signal r : pair;
  alias as_s is s;
  alias as_i is i;
  alias as_o is o;
  alias as_rx is r.x;
  alias as_never is only_aliased;
  alias as_v is v;
  alias as_as_v is as_v; -- a read through it is a read of v
begin
  as_s <= as_i;
  as_o <= s;
  as_rx <= s;
  o2 <= r.x;
  o3 <= as_as_v;
end;
`,
		want: []string{
			"a.vhd:7:13: lint/unused-signal: signal never is never used",
			"a.vhd:7:20: lint/unused-signal: signal only_aliased is " +
				"never used",
		},
	}, {
		name: "latch and sensitivity",
		src: header + `entity e is
  port (a, b, en : in std_logic; y, z : out std_logic);
end;
architecture a of e is
  alias as_a is a;
  alias as_b is b;
  alias as_y is y;
begin
  -- Writing y through as_y on one path is a latch of y; reading a
  -- through as_a, unlisted, names as_a.
  p1 : process (en) begin
    if en = '1' then
      as_y <= as_a;
    end if;
  end process;
  -- The alias in the list covers reads of b.
  p2 : process (as_b) begin
    z <= b;
  end process;
end;
`,
		want: []string{
			"a.vhd:14:7: lint/latch: y is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:14:15: lint/sensitivity-list: as_a is read in the " +
				"process but is not in its sensitivity list",
		},
	}, {
		// An alias declared in the process is not visible in its
		// sensitivity list, so the finding names the signal.
		name: "alias declared in the process",
		src: header + `entity e is
  port (a, b, c : in std_logic; y : out std_logic);
end;
architecture a of e is
  alias as_c is c;
begin
  p : process (a)
    alias lb is b;
    alias lc is as_c;
  begin
    y <= a and lb and lc;
  end process;
end;
`,
		want: []string{
			"a.vhd:12:16: lint/sensitivity-list: b is read in the " +
				"process but is not in its sensitivity list",
			"a.vhd:12:23: lint/sensitivity-list: c is read in the " +
				"process but is not in its sensitivity list",
		},
	}})
}

// TestProcedureCalls: a call assigns only what it passes to an out or
// inout signal parameter.
func TestProcedureCalls(t *testing.T) {
	runCases(t, []lintCase{{
		name: "modes",
		src: header + `entity e is
  port (a, en : in std_logic; y, z : out std_logic);
end;
architecture a of e is
  procedure drive (signal i : in std_logic; signal o : out std_logic;
                   c : in std_logic) is
  begin
    o <= i and c;
  end procedure;
begin
  -- y is driven on one path; a and en are only read by the call.
  p : process (a, en) begin
    z <= '0';
    if en = '1' then
      drive(a, y, en);
    end if;
  end process;
end;
`,
		want: []string{
			"a.vhd:16:16: lint/latch: y is not assigned on every path " +
				"through the process, so it infers a latch",
		},
	}})
}

// TestClockEdgeStyle: 'event in a process is reported only in a design
// that also uses rising_edge or falling_edge, and never in a function.
func TestClockEdgeStyle(t *testing.T) {
	runCases(t, []lintCase{{
		name: "one style",
		src: header + `entity e is port (clk, d : in std_logic; q : out std_logic); end;
architecture a of e is
  function changed (signal s : std_logic) return boolean is
  begin
    return s'event;
  end function;
begin
  p : process (clk) begin
    if clk'event and clk = '1' then
      q <= d;
    end if;
  end process;
end;
`,
	}, {
		// 'event in an if or wait condition is an edge test; in an
		// assertion it is not.
		name: "mixed",
		src: header + `entity e is
  port (clk, d : in std_logic; q, r, w : out std_logic);
end;
architecture a of e is
begin
  p : process (clk) begin
    if clk'event and clk = '1' then
      q <= d;
    end if;
  end process;
  p2 : process (clk) begin
    if falling_edge(clk) then
      r <= d;
    end if;
  end process;
  p3 : process begin
    wait until clk'event and clk = '1';
    assert not d'event report "d changed on the edge";
    w <= d;
  end process;
end;
`,
		want: []string{
			"a.vhd:8:12: lint/clock-edge-style: this edge test uses " +
				"'event; the design also uses rising_edge or falling_edge",
			"a.vhd:18:20: lint/clock-edge-style: this edge test uses " +
				"'event; the design also uses rising_edge or falling_edge",
		},
	}, {
		// 'event in a process inside a generate, and 'event on an
		// alias of the clock, are edge tests like any other.
		name: "generate and alias",
		src: header + `entity e is
  port (clk : in std_logic; d : in std_logic_vector(1 downto 0);
        q, r : out std_logic_vector(1 downto 0); s : out std_logic);
end;
architecture a of e is
  alias c is clk;
begin
  g : for k in 0 to 1 generate
    p : process (clk) begin
      if clk'event and clk = '1' then
        q(k) <= d(k);
      end if;
    end process;
  end generate;
  p2 : process (c) begin
    if c'event and c = '1' then
      s <= d(0);
    end if;
  end process;
  p3 : process (clk) begin
    if rising_edge(clk) then
      r <= d;
    end if;
  end process;
end;
`,
		want: []string{
			"a.vhd:11:14: lint/clock-edge-style: this edge test uses " +
				"'event; the design also uses rising_edge or falling_edge",
			"a.vhd:17:10: lint/clock-edge-style: this edge test uses " +
				"'event; the design also uses rising_edge or falling_edge",
		},
	}})
}

// analyzeAny is analyze without failing on analysis diagnostics: the
// lint findings of a file that also has errors.
func analyzeAny(t *testing.T, src string) *sema.Result {
	t.Helper()
	return sema.Analyze(sema.Input{
		Files:  []sema.Source{{Path: "a.vhd", Text: []byte(src)}},
		Config: config.Defaults(),
	})
}

func hasDiag(ds []diag.Diagnostic, code diag.Code, text string) bool {
	for _, d := range ds {
		if d.Code == code && strings.Contains(d.Message, text) {
			return true
		}
	}
	return false
}

// beside is one file that has errors and the lint findings that must
// still be published for it.
type beside struct {
	name string
	src  string
	// code, when set, must be among the analysis diagnostics. The
	// text must occur in that diagnostic's message.
	code diag.Code
	text string
	want []string
}

func runBeside(t *testing.T, c beside) {
	t.Helper()
	r := analyzeAny(t, c.src)
	if c.code != "" && !hasDiag(r.Diagnostics, c.code, c.text) {
		t.Fatalf("no %s diagnostic mentioning %q:\n%s", c.code, c.text,
			strings.Join(shows(r.Diagnostics), "\n"))
	}
	got := shows(Check(r, allOn))
	want := slices.Clone(c.want)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Errorf("got\n\t%s\nwant\n\t%s",
			strings.Join(got, "\n\t"), strings.Join(want, "\n\t"))
	}
}

// TestLintBesideErrors: a semantic error does not hide lint findings
// that do not depend on the broken name (#119). A syntax error
// withholds only a finding whose signal is named inside the error
// node, where the reference that would silence it may have been
// swallowed. A syntax error that names some other signal leaves the
// finding in place.
func TestLintBesideErrors(t *testing.T) {
	latch := "a.vhd:10:7: lint/latch: y is not assigned on every path " +
		"through the process, so it infers a latch"
	sens := "a.vhd:9:8: lint/sensitivity-list: en is read in the " +
		"process but is not in its sensitivity list"
	unused := []string{
		"a.vhd:3:16: lint/unused-signal: port b is never read",
		"a.vhd:6:10: lint/unused-signal: signal spare is never used",
	}
	kept := append(append([]string{}, unused...), sens, latch)
	for _, c := range []beside{
		{
			name: "undeclared name",
			src: header + `entity e is
  port (a, en, b : in std_logic; y : out std_logic);
end;
architecture a of e is
  signal spare : std_logic;
begin
  p : process (a) begin
    if en = '1' then
      y <= a;
    end if;
  end process;
  assert missing = '1';
end;
`,
			code: diag.SemaUndefined, text: "missing", want: kept,
		}, {
			// `<= other` is a syntax error. It names neither port,
			// spare, en nor y, so every finding stays.
			name: "syntax keeps unrelated",
			src: header + `entity e is
  port (a, en, b : in std_logic; y : out std_logic);
end;
architecture a of e is
  signal spare : std_logic;
begin
  p : process (a) begin
    if en = '1' then
      y <= a;
    end if;
  end process;
  <= other;
end;
`,
			code: diag.SyntaxError, text: "<=", want: kept,
		}, {
			// The only use of spare is inside the error node, so
			// spare is not reported unused. dead is never named
			// there and still is.
			name: "syntax swallows a use",
			src: header + `entity e is
  port (a : in std_logic; y : out std_logic);
end;
architecture a of e is
  signal spare, dead : std_logic;
begin
  y <= a;
  <= spare;
end;
`,
			code: diag.SyntaxError, text: "<=",
			want: []string{
				"a.vhd:6:17: lint/unused-signal: signal dead is never used",
			},
		}, {
			// The else branch's broken assignment names y, so y's
			// latch is withheld. z is not named there and still is.
			name: "syntax swallows one assignment",
			src: header + `entity e is
  port (en, a : in std_logic; y, z : out std_logic);
end;
architecture a of e is
begin
  p : process (en, a) begin
    if en = '1' then
      y <= a;
      z <= a;
    else
      <= y;
    end if;
  end process;
end;
`,
			code: diag.SyntaxError, text: "<=",
			want: []string{
				"a.vhd:10:7: lint/latch: z is not assigned on every " +
					"path through the process, so it infers a latch",
			},
		}, {
			// The `<=` ends the sensitivity list before b. b and c
			// are read and are not names inside that error, so both
			// sensitivity findings stay.
			name: "syntax in the sensitivity list",
			src: header + `entity e is
  port (a, b, c : in std_logic; y : out std_logic);
end;
architecture a of e is
begin
  p : process (a, <= b) begin
    y <= a and b and c;
  end process;
end;
`,
			code: diag.SyntaxError, text: "<=",
			want: []string{
				"a.vhd:8:16: lint/sensitivity-list: b is read in the " +
					"process but is not in its sensitivity list",
				"a.vhd:8:22: lint/sensitivity-list: c is read in the " +
					"process but is not in its sensitivity list",
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) { runBeside(t, c) })
	}
}

// TestLocalProcedures: a call of a procedure declared in the process
// assigns what the procedure body assigns on every path (#140).
func TestLocalProcedures(t *testing.T) {
	runCases(t, []lintCase{{
		name: "issue 140",
		src: header + `entity e is port (a : in std_logic; s : out std_logic); end;
architecture a of e is
begin
  p : process (a)
    procedure sets is
    begin
      s <= '1';
    end procedure;
  begin
    if a = '1' then
      s <= '0';
    else
      sets;
    end if;
  end process;
end;
`,
	}, {
		name: "declaration and body",
		src: header + `entity e is port (a : in std_logic; s : out std_logic); end;
architecture a of e is
begin
  p : process (a)
    procedure sets;
    procedure sets is
    begin
      s <= '1';
    end procedure;
  begin
    if a = '1' then
      s <= '0';
    else
      sets;
    end if;
  end process;
end;
`,
	}, {
		name: "nested call and parameters",
		src: header + `entity e is port (a : in std_logic; s, t : out std_logic); end;
architecture a of e is
begin
  p : process (a)
    procedure inner is
    begin
      s <= '1';
    end procedure;
    procedure outer (x : std_logic) is
    begin
      inner;
      t <= x;
    end procedure;
  begin
    if a = '1' then
      s <= '0';
      t <= '0';
    else
      outer(a);
    end if;
  end process;
end;
`,
	}, {
		// The body assigns s on one path only, and only the call
		// assigns t: both still latch.
		name: "partial body",
		src: header + `entity e is port (a, b : in std_logic; s, t : out std_logic); end;
architecture a of e is
begin
  p : process (a, b)
    procedure sets is
    begin
      if b = '1' then
        s <= '1';
      end if;
    end procedure;
    procedure sett is
    begin
      t <= '1';
    end procedure;
  begin
    if a = '1' then
      s <= '0';
      sett;
    else
      sets;
    end if;
  end process;
end;
`,
		want: []string{
			"a.vhd:18:7: lint/latch: s is not assigned on every path " +
				"through the process, so it infers a latch",
			"a.vhd:19:7: lint/latch: t is not assigned on every path " +
				"through the process, so it infers a latch",
		},
	}, {
		name: "recursion",
		src: header + `entity e is port (a : in std_logic; s : out std_logic); end;
architecture a of e is
begin
  p : process (a)
    procedure again (n : natural) is
    begin
      s <= '1';
      if n > 0 then
        again(n - 1);
      end if;
    end procedure;
  begin
    if a = '1' then
      s <= '0';
    else
      again(3);
    end if;
  end process;
end;
`,
	}})
}

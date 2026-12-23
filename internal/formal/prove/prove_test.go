package prove_test

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/formal/model"
	"github.com/connerohnesorge/gohard/v3/internal/formal/prove"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/simrun"
	"github.com/connerohnesorge/gohard/v3/internal/span"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

var designs = flag.Int("prove.designs", 60,
	"random designs of TestRunsReplay")

type design struct {
	files []sema.Source
	res   *sema.Result
	d     *rtl.Design
	cfg   config.Config
	seeds uint64 // to confirm a run with
}

func read(t testing.TB, top string, files ...sema.Source) *design {
	t.Helper()
	x, why := analyze(top, files...)
	if why != "" {
		t.Fatal(why)
	}
	if err := rtl.Validate(x.d); err != nil {
		t.Fatal(err)
	}
	return x
}

// analyze is read that returns the first error in the source.
func analyze(top string, files ...sema.Source) (x *design, why string) {
	return elaborate(top, false, files...)
}

// elaborate is analyze, with synth.Options.Checks if checks says so.
func elaborate(top string, checks bool, files ...sema.Source) (
	x *design, why string,
) {
	x, why = parse(files...)
	if why != "" {
		return x, why
	}
	d, ds := synth.Elaborate(x.res, synth.Options{Top: top,
		Properties: true, Checks: checks})
	for _, d := range ds {
		if d.Severity == diag.Error &&
			!(checks && d.Code == diag.SynthCombLoop) {
			return x, fmt.Sprintf("%s:%d: %s", d.Path, d.Line, d.Message)
		}
	}
	x.d = d
	return x, ""
}

// parse is analyze without the synthesis.
func parse(files ...sema.Source) (x *design, why string) {
	cfg := config.Defaults()
	cfg.Standard = "2008"
	x = &design{files: files, cfg: cfg, seeds: 1}
	x.res = sema.Analyze(sema.Input{Config: cfg, Jobs: env.Sequential{},
		Files: files})
	for _, d := range x.res.Diagnostics {
		if d.Severity == diag.Error {
			return x, fmt.Sprintf("%s:%d: %s", d.Path, d.Line, d.Message)
		}
	}
	return x, ""
}

func text(s string) sema.Source {
	return sema.Source{Path: "top.vhd", Text: []byte(s)}
}

func (x *design) texts(id span.FileID) *span.Index {
	for _, f := range x.files {
		if f.Path == x.d.FilePath(id) {
			return span.NewIndex(f.Text)
		}
	}
	return nil
}

// run decides the properties and confirms every run in the simulator.
func (x *design) run(t testing.TB, o prove.Options) *prove.Result {
	t.Helper()
	if o.Budget == 0 {
		o.Budget = 50_000_000
	}
	r, err := prove.Run(x.d, o)
	if err != nil {
		t.Fatal(err)
	}
	for i := range r.Props {
		p := &r.Props[i]
		if p.Trace != nil {
			x.confirm(t, r, p)
		}
	}
	return r
}

func (x *design) confirm(t testing.TB, r *prove.Result,
	p *prove.Property,
) {
	t.Helper()
	w, err := r.Witness(p, strings.Repeat("0", 64), x.texts)
	if err != nil {
		t.Fatalf("%s: %v", p.Name, err)
	}
	for seed := range x.seeds {
		c, err := r.Confirm(p, w, simrun.Options{Result: x.res,
			Sim: x.cfg.Simulation, Seed: seed,
			Code: simrun.DefaultCode}, x.texts)
		if err != nil {
			t.Fatalf("%s: %v", p.Name, err)
		}
		// An attempt takes three cycles, so one that ends in the first two
		// after the reset has begun during it.
		two := 2
		if r.Model.Encoding == model.Instant {
			two = 4
		}
		if c.Early && c.Step <= r.Model.ResetSteps+two &&
			x.line(r, p, three) {
			continue
		}
		if !c.OK && !c.Excused {
			t.Errorf("%s: %s at seed %d (hidden %q)\n%s\n%s", p.Name,
				c.Why, seed, w.Hidden, trace.Encode(w.Trace), text0(x))
		}
	}
}

// three is a directive with attempts of three cycles.
var three = regexp.MustCompile(
	`assert never \{[^;\[]*; [^;\[]*; [^;\[]*\};$`)

// line reports whether the line that p starts in matches.
func (x *design) line(r *prove.Result, p *prove.Property,
	re *regexp.Regexp,
) bool {
	at, ok := prove.Place(r.Model.Design, p.Srcs, x.texts)
	lines := strings.Split(text0(x), "\n")
	return ok && at.Line <= len(lines) && re.MatchString(lines[at.Line-1])
}

func text0(x *design) string { return string(x.files[0].Text) }

func statuses(r *prove.Result) string {
	var out []string
	for _, p := range r.Props {
		s := p.Name + " " + p.Status.String()
		if p.Trace != nil {
			s += fmt.Sprint(" ", p.Trace.Steps()-1)
		}
		out = append(out, s)
	}
	return strings.Join(out, "\n")
}

const head = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, a, b, c : in std_logic;
    v : in unsigned(2 downto 0); q : out unsigned(2 downto 0));
end;
architecture rtl of top is
  type state is (idle, one, two);
  signal s : state;
  signal n : unsigned(2 downto 0) := "000";
  default clock is rising_edge(clk);
begin
  q <= n;
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then
        n <= "000";
        s <= idle;
      else
        case s is
          when idle => if a = '1' then s <= one; end if;
          when one => s <= two;
          when two => if b = '1' then s <= idle; end if;
        end case;
        if n /= 5 then
          n <= n + 1;
        end if;
      end if;
    end if;
  end process;
`

// TestStatuses: what each kind of property ends as.
func TestStatuses(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{"p : assert always n <= 5;", "p proved"},
		{"p : assert always n <= 4;", "p refuted 6"},
		{"p : assert always (s = one -> next (s = two)) abort rst;",
			"p proved"},
		{"p : assert always (s = one -> next (s = two));", "p refuted 3"},
		{"p : assert always (s = one -> next! (s = two)) abort rst;",
			"p proved"},
		// b need not come.
		{"p : assert always (s = two -> eventually! (s = idle));",
			"p refuted"},
		{"p : assert always (s = one -> eventually! (s /= one));",
			"p proved"},
		{"m : assume always (s = two -> b = '1');\n" +
			"r : assume always rst = '0';\n" +
			"p : assert always (s = two -> eventually! (s = idle));",
			"p proved"},
		{"p : cover {n = 5};", "p covered"},
		{"p : cover {n = 6};", "p unreachable"},
		{"p : assert n /= 6 report \"x\";", "p proved"},
		{"p : assert n /= 3 report \"x\";", "p refuted"},
		{"m : assume always a = '1'; o : assume always a = '0';\n" +
			"p : assert always n = 7;", "p unknown"},
		// The assumptions contradict each other in a later step.
		{"m : assume always n < 2; o : assume always next[3] a = '1';\n" +
			"o2 : assume always v = 1; r : assume always next[2] rst = '0';\n" +
			"p : assert always n /= 5;", "p unknown"},
		{"m : assume always n < 2; o : assume always next[3] a = '0';\n" +
			"p : assert always n /= 5;", "p proved"},
		// The simulation counts from an edge during the reset.
		{"p : assert next[2] a = '1';", "p refuted"},
		{"p : assert always (a -> prev(n) <= n or prev(rst) = '1');",
			"p proved"},
		{"p : assert always (a -> prev(n) = n);", "p refuted"},
		{"p : assert always (a and b -> next[2] (c));", "p refuted"},
		{"p : assert always not is_x(a);", "p unknown"},
	} {
		x := read(t, "top", text(head+c.body+"\nend;\n"))
		if got := statuses(x.run(t, prove.Options{})); !strings.HasPrefix(
			got, c.want) {
			t.Errorf("%s: %s, want %s", c.body, got, c.want)
		}
	}
}

func corpus(t testing.TB, name string) []sema.Source {
	t.Helper()
	fs, err := filepath.Glob("../../../testdata/corpus/" + name +
		"/*.vhd")
	if err != nil || len(fs) == 0 {
		t.Fatal(name, err)
	}
	var out []sema.Source
	for _, f := range fs {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		out = append(out, sema.Source{Path: filepath.Base(f), Text: b})
	}
	return out
}

func (r *random) pick(xs ...string) string {
	return xs[env.Intn(&r.s, len(xs))]
}

type random struct{ s env.SplitMix64 }

func (r *random) cond() string {
	return r.pick("a = '1'", "b = '1'", "c = '1'", "n = 3", "n > v",
		"s = one", "s /= idle", "v(0) = '1'", "rst = '0'",
		"prev(n) = n", "rose(a)", "stable(v)", "not (b and c)")
}

func (r *random) directive() string {
	x, y, z := r.cond(), r.cond(), r.cond()
	if strings.HasPrefix(x, "not") {
		x = "a = '1'"
	}
	if r.pick("vhdl", "", "", "", "", "", "", "") != "" {
		return fmt.Sprintf("assert %s or %s report \"x\"",
			r.pick("n /= 3", "a = '1'"), r.pick("n /= v", "s /= two"))
	}
	return fmt.Sprintf(r.pick(
		"assert always {%s; %s} |-> next (%s)",
		"assert always {%s; %s} |=> {%s}",
		"assert always {%s; true[*0 to 2]; %s} |-> (%s)",
		"assert never {%s; %s; %s}",
		"assert always ((%s) -> ((%s) until (%s)))",
		"assert always ((%s) -> ((%s) before! (%s)))",
		"assert always ((%s) -> next_event(%s)[2](%s))",
		"assert always ((%s) -> next![2] (%s)) abort (%s)",
		"cover {%s; %s; %s}",
	), x, y, z)
}

// TestRunsReplay: every run found for random properties does in the
// simulator what the engines say, at the same step.
func TestRunsReplay(t *testing.T) {
	count := map[prove.Status]int{}
	for i := range *designs {
		// Each design has a seed of its own, to be found again alone.
		r := &random{env.SplitMix64{State: uint64(i)}}
		body := ""
		for k := range 4 {
			body += fmt.Sprintf("  p%d : %s;\n", k, r.directive())
		}
		src := head
		if i%3 == 1 {
			src = asyncReset
		}
		if i%3 == 2 {
			src = strings.ReplaceAll(src, "if rising_edge",
				"if falling_edge")
		}
		x := read(t, "top", text(src+body+"end;\n"))
		before := t.Failed()
		for _, p := range x.run(t, prove.Options{Depth: 12,
			Budget: 5_000_000}).Props {
			count[p.Status]++
		}
		if t.Failed() && !before {
			t.Logf("this was design %d", i)
		}
	}
	t.Log(count)
	if count[prove.Refuted] < 40 || count[prove.Covered] < 5 ||
		count[prove.Proved] < 5 {
		t.Errorf("too few of a kind: %v", count)
	}
}

const asyncReset = `library ieee;
use ieee.std_logic_1164.all;
use ieee.numeric_std.all;
entity top is
  port (clk, rst, a, b, c : in std_logic;
    v : in unsigned(2 downto 0); q : out unsigned(2 downto 0));
end;
architecture rtl of top is
  type state is (idle, one, two);
  signal s : state;
  signal n : unsigned(2 downto 0);
  default clock is rising_edge(clk);
begin
  q <= n;
  process (clk, rst) begin
    if rst = '1' then
      n <= "000";
      s <= idle;
    elsif rising_edge(clk) then
      if a = '1' then
        n <= n + v;
      end if;
      case s is
        when idle => if a = '1' then s <= one; end if;
        when one => s <= two;
        when two => if b = '1' then s <= idle; end if;
      end case;
    end if;
  end process;
`

// TestCorpus: the PSL designs of the corpus end as their simulations
// say, and b_twice, which no simulation hits, cannot be hit.
func TestCorpus(t *testing.T) {
	for _, c := range []struct{ name, want string }{
		{"psl_simple", "b_twice unreachable"},
		{"psl_halt", "ack_next refuted 3"},
		{"psl_vunit", "ack_next refuted 3"},
		{"md_resolve", "bus_io.drivers refuted 0"},
	} {
		x := read(t, c.name, corpus(t, c.name)...)
		x.seeds = 4
		r := x.run(t, prove.Options{Depth: 20, Budget: 20_000_000})
		t.Logf("%s:\n%s", c.name, statuses(r))
		if !strings.Contains(statuses(r), c.want) || len(r.Props) == 0 {
			t.Errorf("%s: %s", c.name, statuses(r))
		}
		for _, p := range r.Props {
			if p.Reason != "" {
				t.Logf("%s: %s", p.Name, p.Reason)
			}
		}
	}
}

// TestBus: two drivers that differ are a violation that the simulator
// shows as X, also between the edges of a clock.
func TestBus(t *testing.T) {
	const bus = `library ieee; use ieee.std_logic_1164.all;
entity top is
  port (clk, rst, x, y : in std_logic; b : out std_logic);
end;
architecture rtl of top is
  signal s, t : std_logic;
  signal n : std_logic_vector(1 downto 0);
  signal w : std_logic;
begin
  process (clk) begin
    if rising_edge(clk) then
      if rst = '1' then n <= "00";
      else n <= x & (y WHEN2); end if;
    end if;
  end process;
  s <= n(1); t <= n(0);
  w <= '1' when s = '1' else 'Z';
  w <= '0' when t = '1' else 'Z';
  b <= w;
end;
`
	for _, c := range []struct{ and, want string }{
		{"", "w.drivers refuted 2"}, {"and not x", "w.drivers proved"},
	} {
		x := read(t, "top", text(strings.Replace(bus, "WHEN2", c.and,
			1)))
		r := x.run(t, prove.Options{})
		if got := statuses(r); got != c.want {
			t.Errorf("%q: %s, want %s", c.and, got, c.want)
		}
	}
}

// TestKnown: a certificate saves the search, and a changed one or one
// for another design does not count.
func TestKnown(t *testing.T) {
	x := read(t, "top", text(head+"p : assert always n <= 5;\nend;\n"))
	r := x.run(t, prove.Options{})
	cert := r.Props[0].Proof
	if len(cert) == 0 {
		t.Fatal("no certificate")
	}
	try := func(x *design, c []byte) prove.Status {
		return x.run(t, prove.Options{Budget: 1,
			Known: func(string) []byte { return c }}).Props[0].Status
	}
	if s := try(x, cert); s != prove.Proved {
		t.Errorf("with the certificate: %v", s)
	}
	bad := slices.Clone(cert)
	i := strings.LastIndex(string(bad), "\n-")
	if i < 0 {
		t.Logf("%s", cert)
	} else {
		bad = append(bad[:i+1], bad[i+2:]...)
		if s := try(x, bad); s == prove.Proved {
			t.Error("a changed certificate counts")
		}
	}
	y := read(t, "top", text(head+"p : assert always n <= 4;\nend;\n"))
	if s := try(y, cert); s == prove.Proved {
		t.Error("the certificate of another design counts")
	}
}

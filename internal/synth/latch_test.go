package synth_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// TestLatchPaths: a latch comes with the branches that do not assign it,
// each at its condition or choice.
func TestLatchPaths(t *testing.T) {
	const head = `library ieee;
use ieee.std_logic_1164.all;
entity top is
  port (a, b, c : in std_ulogic; s : in std_ulogic_vector(1 downto 0);
    q, r : out std_ulogic);
end entity;
architecture rtl of top is
begin
  process (all)
  begin
`
	for _, x := range []struct{ body, want string }{
		{"if a = '1' then q <= b; end if;",
			"q: a = '1': not assigned if no condition holds"},
		{"q <= '0'; if a = '1' then q <= b; end if;", ""},
		{"if a = '1' then q <= b; else q <= c; end if;", ""},
		{"if a = '1' then q <= b; end if; q <= c;", ""},
		{"if a = '1' then q <= b; elsif b = '1' then r <= c; " +
			"else q <= c; end if;", "q: b = '1': not assigned in this " +
			"branch\nr: a = '1': not assigned in this branch; b = '1': " +
			"not assigned if this is false"},
		{"case s is when \"00\" => q <= a; when \"01\" => null; " +
			"when others => q <= b; end case;",
			"q: \"01\": not assigned for this choice"},
		{"case s is when \"00\" => q <= a; when others => null; " +
			"end case;", "q: s: not assigned for the other values"},
		{"if a = '1' then if b = '1' then q <= c; end if; " +
			"else q <= '0'; end if;",
			"q: b = '1': not assigned if no condition holds"},
		{"if a = '1' then q <= b; end if; " +
			"if b = '1' then q <= c; end if;",
			"q: a = '1': not assigned if no condition holds; " +
				"b = '1': not assigned if no condition holds"},
		{"q <= b when a = '1';",
			"q: a = '1': not assigned if no condition holds"},
	} {
		text := head + "    " + x.body + "\n  end process;\nend;\n"
		p := file(text)
		d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
		if d == nil {
			t.Fatal(show(ds))
		}
		lines := strings.Split(text, "\n")
		var got []string
		for _, g := range ds {
			if g.Code != diag.SynthLatch {
				continue
			}
			var rs []string
			for _, r := range g.Related {
				rs = append(rs, fmt.Sprintf("%s: %s",
					lines[r.Line-1][r.Col-1:r.EndCol-1], r.Message))
			}
			got = append(got, lines[g.Line-1][g.Col-1:g.EndCol-1]+": "+
				strings.Join(rs, "; "))
		}
		if s := strings.Join(got, "\n"); s != x.want {
			t.Errorf("%s\ngot  %s\nwant %s", x.body, s, x.want)
		}
	}
}

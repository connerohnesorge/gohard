package hier

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
)

func TestOverride(t *testing.T) {
	r := sema.Analyze(sema.Input{Config: config.Defaults(),
		Files: []sema.Source{{Path: "a.vhd", Text: []byte(`
entity e is
  generic (n : positive; m : natural := n + 1; s : string := "a");
  port (p : in bit_vector(n - 1 downto 0));
end entity;
architecture a of e is begin end architecture;`)}}})
	for _, c := range []struct {
		set  []Override
		want string // the values of n, m and s
		bad  string
	}{
		{nil, "? ? \"a\"", ""},
		{[]Override{{"N", "3"}}, `3 4 "a"`, ""},
		{[]Override{{"n", "3"}, {"m", "9"}, {"s", "xy"}}, `3 9 "xy"`, ""},
		{[]Override{{"n", "0"}}, `? ? "a"`, "generic n: "},
		{[]Override{{"n", "3"}, {"q", "0"}}, `3 4 "a"`,
			"e has no generic constant q"},
	} {
		h := Build(r, Options{Tops: []string{"e"}, Generics: c.set})
		var got []string
		for _, g := range h.Tops[0].Generics {
			s := "?"
			if g.Known {
				s = g.Value.Image()
			}
			got = append(got, s)
		}
		if g := strings.Join(got, " "); g != c.want {
			t.Errorf("%v: got %s, want %s", c.set, g, c.want)
		}
		if b := strings.Join(h.BadGenerics, "\n"); (b == "") !=
			(c.bad == "") || !strings.HasPrefix(b, c.bad) {
			t.Errorf("%v: got %q, want %q", c.set, b, c.bad)
		}
	}
}

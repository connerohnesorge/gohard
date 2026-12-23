package resolve

import (
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

// bindFiles bind the components of b.vhd in a specification of its own and in
// the configuration declaration c.vhd, with a map for the instance in the
// block. A mark names each use of a declaration, whose own mark has "!".
var bindFiles = map[string]string{
	"a.vhd": `package p is
  function /*!conv*/conv (x : integer) return integer;
end package;
package body p is
  function conv (x : integer) return integer is begin return x; end;
end package body;
entity leaf is
  generic (/*!G*/G : natural := 0);
  port (/*!X*/X : in integer; /*!Y*/Y : out integer);
end entity;
architecture rtl of leaf is begin Y <= X + G; end architecture;
`,
	"b.vhd": `entity top is end entity;
use work.p.all;
architecture rtl of top is
  component /*!cell*/cell is
    generic (/*!W*/W : natural := 1);
    port (/*!I*/I : in integer; /*!O*/O : out integer);
  end component;
  signal s, t : integer;
  for /*u*/u : /*cell*/cell use entity work.leaf(rtl)
    generic map (/*G*/G => /*W*/W)
    port map (/*X*/X => /*conv*/conv(/*I*/I), /*Y*/Y => /*O*/O);
begin
  /*!u*/u : /*cell*/cell port map (/*I*/I => s, /*O*/O => t);
  k : block
    signal /*!z*/z : integer;
  begin
    /*!v*/v : /*cell*/cell port map (s, t);
  end block;
end architecture;
`,
	"c.vhd": `configuration cfg of top is
  for rtl
    for u : cell generic map (/*G*/G => /*W*/W);
    end for;
    for k
      for /*v*/v : /*cell*/cell use entity work.leaf(rtl)
        generic map (/*G*/G => /*W*/W + 1)
        port map (/*X*/X => /*z*/z, /*Y*/Y => /*O*/O);
      end for;
    end for;
  end for;
end configuration;
`,
}

// TestBindingMaps: the names in the maps of binding indications go to
// the generics and ports of the entity and the component and to the
// signals of the block, also in a configuration declaration.
func TestBindingMaps(t *testing.T) {
	var srcs []sema.Source
	paths := slices.Sorted(maps.Keys(bindFiles))
	for _, p := range paths {
		srcs = append(srcs, sema.Source{Path: p,
			Text: []byte(bindFiles[p])})
	}
	r := sema.Analyze(sema.Input{Files: srcs, Config: config.Defaults()})
	if len(r.Diagnostics) > 0 {
		t.Fatalf("diagnostics: %v", r.Diagnostics)
	}
	decl := map[string]string{}
	uses := map[string][]string{}
	type use struct {
		path string
		off  int
		name string
	}
	var all []use
	for _, p := range paths {
		text := bindFiles[p]
		for i := 0; ; {
			a := strings.Index(text[i:], "/*")
			if a < 0 {
				break
			}
			b := strings.Index(text[i+a:], "*/")
			name := text[i+a+2 : i+a+b]
			i += a + b + 2
			at := fmt.Sprintf("%s:%d", p, i)
			if n, ok := strings.CutPrefix(name, "!"); ok {
				decl[n] = at
				continue
			}
			all = append(all, use{p, i, name})
			uses[name] = append(uses[name], at)
		}
	}
	if len(all) != 23 {
		t.Fatalf("%d marks", len(all))
	}
	for _, u := range all {
		if got := locs(Definition(r, u.path, u.off)); got !=
			decl[u.name] {
			t.Errorf("%s at %s:%d goes to %s, want %s", u.name, u.path,
				u.off, got, decl[u.name])
		}
		h, ok := HoverAt(r, u.path, u.off)
		if !ok || !strings.Contains(strings.ToLower(fmt.Sprint(h)),
			strings.ToLower(u.name)) {
			t.Errorf("hover of %s at %s:%d: %v", u.name, u.path, u.off, h)
		}
	}
	for name, at := range uses {
		p, o, _ := strings.Cut(decl[name], ":")
		var off int
		if _, err := fmt.Sscan(o, &off); err != nil {
			t.Fatal(err)
		}
		got := locs(References(r, p, off, false))
		for _, a := range at {
			if !slices.Contains(strings.Fields(got), a) {
				t.Errorf("references of %s: %s without %s", name, got, a)
			}
		}
	}
}

// TestRenameBound: the default binding goes by names (LRM 7.3.3), so a
// port of a component is renamed with that of its entity, from either; a
// port of an entity that another entity's component binds explicitly is
// not.
func TestRenameBound(t *testing.T) {
	src := map[string]string{"t.vhd": `entity e is port (p : in bit); end;
architecture a of e is signal q : bit; begin q <= p; end;
entity f is port (p : in bit); end;
entity t is end;
architecture a of t is
  component e is port (p : in bit); end component;
  component c is port (p : in bit); end component;
  signal s : bit;
  for all : c use entity work.f port map (p => p);
begin
  g : if true generate
    u : e port map (p => s);
  end generate;
  v : c port map (p => s);
end;
`}
	text := src["t.vhd"]
	r := sema.Analyze(sema.Input{Files: []sema.Source{{Path: "t.vhd",
		Text: []byte(text)}}, Config: config.Defaults()})
	comp := strings.Index(text, "component e is")
	want := strings.Replace(text, "e is port (p", "e is port (new", 2)
	want = strings.Replace(want, "q <= p", "q <= new", 1)
	want = strings.Replace(want, "u : e port map (p", "u : e port map (new",
		1)
	for _, off := range []int{strings.Index(text, "p : in"),
		comp + strings.Index(text[comp:], "p : in")} {
		edits, err := Rename(r, "t.vhd", off, "new2")
		if err != nil {
			t.Fatal(err)
		}
		if got := apply(src, edits)["t.vhd"]; got !=
			strings.ReplaceAll(want, "new", "new2") {
			t.Errorf("rename at %d:\n%s", off, got)
		}
	}
	if _, err := Rename(r, "t.vhd", strings.Index(text, "p : in"),
		"q"); err == nil {
		t.Error("a name of the architecture is taken")
	}
}

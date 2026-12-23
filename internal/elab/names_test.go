package elab

import (
	"slices"
	"testing"
)

// TestUnlabeledProcesses: the processes of an entity and of its
// architecture are in one scope and have names of their own.
func TestUnlabeledProcesses(t *testing.T) {
	d, ds := Elaborate(analyze(t, `entity d is
  port (a : in bit);
begin
  assert a = '0';
  assert a = '1';
end;
architecture r of d is
  signal y : bit;
begin
  y <= a;
end;
entity tb is end;
architecture t of tb is
  signal a : bit;
begin
  u : entity work.d port map (a);
  a <= '1';
end;
`), Options{Top: "tb"})
	if len(ds) > 0 {
		t.Fatal(ds)
	}
	var got []string
	for _, p := range d.Model.Processes {
		got = append(got, p.Path)
	}
	slices.Sort(got)
	want := []string{"tb._p0", "tb.u._p0", "tb.u._p1", "tb.u._p2"}
	if !slices.Equal(got, want) {
		t.Errorf("%q, want %q", got, want)
	}
}

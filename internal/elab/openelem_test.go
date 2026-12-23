package elab

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/eval"
)

// TestOpenElements: a port or signal with elements of an unconstrained
// type, whose bounds its constraint or its actual gives, is a gap of
// GoHard and never an error of the design.
func TestOpenElements(t *testing.T) {
	for name, src := range map[string]string{
		"port": `entity t is end;
architecture a of t is
  type mat is array (natural range <>) of bit_vector;
  signal n : mat(0 to 1)(0 to 1);
begin
  b : block is
    port (m : in mat(0 to 1));
    port map (m => n);
  begin
    assert m(0) = "00";
  end block;
end;
`,
		"signal": `entity t is end;
architecture a of t is
  type rec is record b : bit_vector; end record;
  signal m : rec(b(1 to 3));
begin
  assert m.b = "000";
end;
`,
	} {
		n := 0
		_, ds := Elaborate(analyze(t, src), Options{Top: "t",
			Budget: eval.NewBudget(0),
			Code:   Interpreter(InterpOptions{})})
		for _, d := range ds {
			if d.Severity != diag.Error {
				continue
			}
			n++
			if d.Code != diag.UnsupportedConstruct ||
				!strings.Contains(d.Message, "elaborating m") {
				t.Errorf("%s: %s: %s", name, d.Code, d.Message)
			}
		}
		if n != 1 {
			t.Errorf("%s: %d errors, want 1", name, n)
		}
	}
}

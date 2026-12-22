package synthtest

import (
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

// TestMinimize: a fault that needs a subtraction of 8 bits is found in a
// few lines, and the calls stay within the budget.
func TestMinimize(t *testing.T) {
	text := Processes(3)
	calls := 0
	fails := func(s string) bool {
		calls++
		d, f := Lower(s)
		if f != nil {
			return false
		}
		for _, m := range d.Modules {
			for i := range m.Cells {
				if m.Cells[i].Kind == rtl.Sub {
					return true
				}
			}
		}
		return false
	}
	if !fails(text) {
		t.Fatal("the design has no subtraction")
	}
	calls = 0
	small := Minimize(text, 3000, fails)
	if !fails(small) {
		t.Fatalf("the result does not fail:\n%s", small)
	}
	if n := strings.Count(small, "\n"); n > 25 || calls > 3001 {
		t.Errorf("%d lines after %d calls:\n%s", n, calls, small)
	}
	if again := Minimize(text, 3000, fails); again != small {
		t.Error("another run has another result")
	}
	calls = 0
	if Minimize(text, 7, fails); calls > 7 {
		t.Errorf("%d calls with a budget of 7", calls)
	}
}

// FuzzMinimize: any text and any oracle give a text that still fails.
func FuzzMinimize(f *testing.F) {
	f.Add("a (b + c(d));\nif x then\ny;\nend if;", "c")
	f.Add("(((", "(")
	f.Fuzz(func(t *testing.T, text, need string) {
		if len(text) > 2000 || !strings.Contains(text, need) {
			return
		}
		out := Minimize(text, 300, func(s string) bool {
			return strings.Contains(s, need)
		})
		if !strings.Contains(out, need) || len(out) > len(text) {
			t.Errorf("%q from %q", out, text)
		}
	})
}

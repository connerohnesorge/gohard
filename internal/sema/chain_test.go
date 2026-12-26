package sema

import (
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/env/realenv"
)

// TestLongChains: a generated constant with a 100,000-term operator
// chain (a left-nested tree as deep as it has terms) analyzes without
// errors in linear time. The unsupported-construct walk used to
// ask every node whether it is inactive by walking its ancestors,
// which took minutes on this input, and the check of assignment targets
// did it again. The limit is far above the 12 seconds it takes now.
func TestLongChains(t *testing.T) {
	if testing.Short() {
		t.Skip("long input")
	}
	if raceEnabled {
		// 8 minutes and 3 GB under the race detector (#52), and the
		// test has no goroutines of its own.
		t.Skip("too slow with -race")
	}
	const n = 100_000
	sum := strings.Repeat("1 + ", n-1) + "1"
	cat := strings.Repeat(`"ab" & `, n-1) + `"ab"`
	src := "package p is\n  constant d : integer := " + sum + ";\n" +
		"  constant s : string := " + cat + ";\nend;\n"
	clock := realenv.New(realenv.Options{}).Clock
	start := clock.Now()
	r := analyze(t, map[string]string{"p.vhd": src}, nil)
	if d := clock.Now().Sub(start); d > 5*time.Minute {
		t.Errorf("the analysis took %v", d)
	}
	// Evaluating the 200,000-character string by repeated copying
	// exceeds the step budget: that is the step-limit warning, not an
	// error.
	for _, d := range r.Diagnostics {
		if d.Code != "sema/eval-limit" {
			t.Errorf("%d:%d: %s: %.200s", d.Line, d.Col, d.Code,
				d.Message)
		}
	}
}

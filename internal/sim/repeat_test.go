package sim

import (
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/trace"
)

func sameDiag(a, b diag.Diagnostic) bool { return diag.Compare(a, b) == 0 }

// firsts is ds without the later copies of each: what Diagnostics keeps.
func firsts(ds []diag.Diagnostic) []diag.Diagnostic {
	var out []diag.Diagnostic
	for _, d := range ds {
		if !slices.ContainsFunc(out, func(x diag.Diagnostic) bool {
			return sameDiag(x, d)
		}) {
			out = append(out, d)
		}
	}
	return out
}

// reporter reports text(n) at line 5 in its n-th cycle, every 1 fs.
func reporter(text func(n int) string) *Model {
	m := &Model{Testbench: "tb"}
	m.Processes = []Process{{Path: "tb.p",
		Code: &fn{f: func(c *Ctx, n int) (Wait, error) {
			if err := c.Report(Report{Severity: trace.Warning,
				Message: text(n),
				Src:     SrcRef{Path: "tb.vhd", Line: 5, Col: 1},
			}); err != nil {
				return Wait{}, err
			}
			return waitFor(1)
		}}}}
	return m
}

// TestRepeatedReport: a report in a loop is one diagnostic and a
// checkpoint of constant size however often it runs, while the trace
// and Reported get each one; texts that differ, as with now in them,
// are all kept.
func TestRepeatedReport(t *testing.T) {
	size := map[int]int64{}
	for _, n := range []int{100, 10000} {
		made := 0
		k, r := run(t, reporter(func(int) string { return "tick" }),
			Options{TimeBudget: Time(n), Reported: func(
				diag.Diagnostic,
			) {
				made++
			}})
		ds := k.Diagnostics()
		// The second one is sim/budget-exceeded.
		if len(ds) != 2 || ds[0].Message != "report warning: tick" ||
			ds[0].Line != 5 || ds[1].Code != diag.SimBudgetExceeded {
			t.Fatalf("%d: %v", n, ds)
		}
		if made < n || len(r.events) != made-1 {
			t.Errorf("%d: %d reported, %d events", n, made,
				len(r.events))
		}
		size[n] = k.CloneSize()
	}
	if size[100] != size[10000] {
		t.Errorf("checkpoint sizes %v", size)
	}
	k, r := run(t, reporter(func(n int) string {
		return "at " + itoa(int64(n))
	}), Options{TimeBudget: 1000})
	if got := len(k.Diagnostics()); got != len(r.events)+1 ||
		got < 1000 {
		t.Errorf("%d diagnostics of %d reports", got, len(r.events))
	}
}

// TestRepeatedReportClone: a Clone and its original each know what was
// reported before the copy, and neither sees what the other reports
// later.
func TestRepeatedReportClone(t *testing.T) {
	text := func(n int) string { return itoa(int64(n % 40)) }
	k := mustKernel(t, reporter(text), Options{TimeBudget: 100,
		Writer: &rec{}})
	k.Run(20)
	early := k.Diagnostics()
	c := k.Clone()
	c.SetWriter(&rec{})
	k.RunAll(7, nil)
	if !slices.EqualFunc(c.Diagnostics(), early, sameDiag) {
		t.Fatalf("the clone changed: %v", c.Diagnostics())
	}
	c.RunAll(3, nil)
	got := c.Diagnostics()
	if len(got) != 41 || !slices.EqualFunc(got, k.Diagnostics(),
		sameDiag) || !slices.EqualFunc(got, firsts(got), sameDiag) {
		t.Errorf("clone %v\noriginal %v", got, k.Diagnostics())
	}
	if since := k.DiagnosticsSince(len(early)); !slices.EqualFunc(
		since, got[len(early):], sameDiag) {
		t.Errorf("since %d: %v", len(early), since)
	}
}

// TestRepeatedReportWhole: diagnostics that differ in a field that
// diag.Compare looks at, the end and related locations included, are
// all kept.
func TestRepeatedReportWhole(t *testing.T) {
	k := mustKernel(t, reporter(nil), Options{})
	d := diag.New(diag.SimAssertNote, "report", "x")
	end := d
	end.EndLine, end.EndCol = 2, 3
	warn := d
	warn.Severity = diag.Warning
	rel := d.WithRelated(diag.Related{Path: "b.vhd", Line: 1})
	all := []diag.Diagnostic{d, end, warn, rel,
		diag.New(diag.SimAssertNote, "report", "y")}
	for range 2 {
		for _, x := range all {
			k.report(SrcRef{}, x)
			k.report(SrcRef{Path: "a.vhd", Line: 3, Col: 1}, x)
		}
	}
	want := diag.Normalize(slices.Concat(all, func() (
		out []diag.Diagnostic,
	) {
		for _, x := range all {
			out = append(out, x.At("a.vhd", 3, 1))
		}
		return out
	}()))
	if got := diag.Normalize(k.Diagnostics()); !slices.EqualFunc(got,
		want, sameDiag) {
		t.Errorf("got %v, want %v", got, want)
	}
}

// TestReportHashCollision: two diagnostics with the same hash are both
// kept, once each.
func TestReportHashCollision(t *testing.T) {
	k := mustKernel(t, reporter(nil), Options{})
	x := diag.New(diag.SimAssertNote, "report", "x")
	y := diag.New(diag.SimAssertNote, "report", "y")
	k.report(SrcRef{}, x)
	h, _ := k.find(&y)
	k.seen[h] = 0 // as if x had it
	for range 2 {
		k.report(SrcRef{}, y)
		k.report(SrcRef{}, x)
	}
	if got := k.Diagnostics(); !slices.EqualFunc(got,
		[]diag.Diagnostic{x, y}, sameDiag) {
		t.Errorf("got %v", got)
	}
}

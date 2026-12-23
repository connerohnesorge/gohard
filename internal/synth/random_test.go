package synth_test

import (
	"strconv"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/gen/vhdlgen"
	"github.com/connerohnesorge/gohard/v3/internal/rtl"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
	"github.com/connerohnesorge/gohard/v3/internal/synth/synthtest"
)

// checkRandom lowers the random design of a seed and compares it with
// the simulator.
func checkRandom(t *testing.T, seed uint64) {
	t.Helper()
	text := synthtest.Processes(seed)
	p := file(text)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatalf("seed %d: no design\n%s\n%s", seed, show(ds), text)
	}
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v\n%s", seed, err, text)
	}
	a, err := agree(t, p, d, seed, 60, warmUp)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if a.Err() != nil || a.Counts[rtl.Equal] == 0 {
		t.Errorf("seed %d: %v\n%s", seed, a.Err(), text)
	}
}

// Random processes agree with the simulator.
func TestRandom(t *testing.T) {
	n := 25 * *seeds
	if testing.Short() {
		n = min(n, 20)
	}
	for seed := range n {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			checkRandom(t, seed)
		})
	}
}

// FuzzRandom looks for a disagreement further out.
func FuzzRandom(f *testing.F) {
	f.Add(uint64(1000))
	f.Fuzz(func(t *testing.T, seed uint64) { checkRandom(t, seed) })
}

// FuzzElaborate lowers every entity of generated designs, most of which
// are no hardware: it reports or returns a valid design, never panics.
func FuzzElaborate(f *testing.F) {
	for i := range uint64(12) {
		f.Add(i, []byte{byte(i), 3, byte(7 * i)})
	}
	f.Fuzz(func(t *testing.T, seed uint64, data []byte) {
		g := vhdlgen.Generate(seed, data, vhdlgen.Options{
			Standard: "2008", Racy: seed%2 == 1})
		var p project
		for _, x := range g.Files {
			p.files = append(p.files, sema.Source{Path: x.Path,
				Text: x.Text})
		}
		p.survey = true
		r := analyze(t, p)
		for _, u := range r.Units {
			if u.Kind != sema.UnitEntity || u.Library != "work" {
				continue
			}
			o := p.options("work." + string(u.Name))
			o.StepBudget = 200_000
			d, ds := synth.Elaborate(r, o)
			errs := 0
			for _, x := range ds {
				if x.Severity == diag.Error {
					errs++
				}
			}
			if (d == nil) != (errs > 0) {
				t.Errorf("%s: design %v with %d errors", u.Name, d != nil,
					errs)
			}
			if d != nil {
				if err := rtl.Validate(d); err != nil {
					t.Errorf("%s: %v", u.Name, err)
				}
			}
		}
	})
}

// checkText is checkRandom for the design text of a seed.
func checkText(t *testing.T, text string, seed uint64) {
	t.Helper()
	p := file(text)
	d, ds := synth.Elaborate(analyze(t, p), p.options("top"))
	if d == nil {
		t.Fatalf("seed %d: no design\n%s", seed, show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	a, err := agree(t, p, d, 2*seed, 80, warmUp)
	if err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if a.Err() != nil || a.Counts[rtl.Equal] == 0 {
		t.Errorf("seed %d: %v", seed, a.Err())
	}
	// What a proof is about keeps every unknown value: it may know less.
	o := p.options("top")
	o.Properties = true
	if d, ds = synth.Elaborate(analyze(t, p), o); d == nil {
		t.Fatalf("seed %d: no design for proofs\n%s", seed, show(ds))
	}
	if err := rtl.Validate(d); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if a, err = agree(t, p, d, 2*seed, 80, warmUp); err != nil {
		t.Fatalf("seed %d: %v", seed, err)
	}
	if a.Counts[rtl.Mismatch] > 0 || a.Counts[rtl.Equal] == 0 {
		t.Errorf("seed %d, for proofs: %v", seed, a.Err())
	}
}

// TestWide: types and statements that TestRandom does not have.
func TestWide(t *testing.T) {
	n := 25 * *seeds
	if testing.Short() {
		n = min(n, 20)
	}
	for seed := range n {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			checkText(t, synthtest.Wide(seed), seed)
		})
	}
}

// TestStores: memories, latches, buses and clocks made by logic.
func TestStores(t *testing.T) {
	n := 25 * *seeds
	if testing.Short() {
		n = min(n, 20)
	}
	for seed := range n {
		t.Run(strconv.FormatUint(seed, 10), func(t *testing.T) {
			t.Parallel()
			checkText(t, synthtest.Stores(seed), seed)
		})
	}
}

package synth_test

import (
	"os"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
)

func TestScratch(t *testing.T) {
	path := os.Getenv("SYNTH_FILE")
	if path == "" {
		t.Skip()
	}
	var p project
	for _, f := range strings.Fields(path) {
		b, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		p.files = append(p.files, sema.Source{Path: strings.TrimPrefix(f, "/"),
			Text: b})
	}
	d := lower(t, analyze(t, p), os.Getenv("SYNTH_TOP"))
	if os.Getenv("SYNTH_SHOW") != "" {
		t.Logf("\n%s", rtl.Encode(d))
	}
	for seed := range uint64(4) {
		a, err := agree(t, p, d, seed, 200)
		if err != nil {
			t.Fatal(err)
		}
		t.Log(a.Counts, a.Err())
		if a.Err() != nil {
			t.Fail()
		}
	}
}

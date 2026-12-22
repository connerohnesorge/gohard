package synthtest

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

var from = flag.Uint64("synthtest.from", 0, "the first seed")
var count = flag.Uint64("synthtest.n", 40, "the number of designs")

// TestSeeds replays the designs that once failed (testdata/seeds).
func TestSeeds(t *testing.T) {
	fs, err := filepath.Glob("../../../testdata/seeds/synth/*.vhd")
	if err != nil || len(fs) == 0 {
		t.Fatalf("no seeds: %v", err)
	}
	for _, f := range fs {
		t.Run(filepath.Base(f), func(t *testing.T) {
			b, err := os.ReadFile(f)
			if err != nil {
				t.Fatal(err)
			}
			head := map[string]string{}
			for l := range strings.Lines(string(b)) {
				l, ok := strings.CutPrefix(l, "-- ")
				if !ok {
					break
				}
				if k, v, ok := strings.Cut(l, ": "); ok {
					head[k] = strings.TrimSpace(v)
				}
			}
			seed, err := strconv.ParseUint(head["seed"], 10, 64)
			if err != nil {
				t.Fatal(err)
			}
			_, _, got := Check(string(b), seed)
			switch want := head["want"]; {
			case want == "" && got != nil:
				t.Error(got)
			case want != "" && (got == nil ||
				!strings.Contains(got.Error(), want)):
				t.Errorf("%v, want %s", got, want)
			}
		})
	}
}

// TestDesigns takes random designs through every check without a tool.
func TestDesigns(t *testing.T) {
	for i := range *count {
		seed := *from + i
		t.Run(fmt.Sprint(seed), func(t *testing.T) {
			t.Parallel()
			text := Design(seed)
			if _, _, f := Check(text, seed); f != nil {
				t.Errorf("%v\n%s", f, text)
			}
		})
	}
}

package cli

import (
	"path/filepath"
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
)

// TestGlobFoldsCase: on a disk that folds case (#139) a vcom wildcard
// matches names in any case, as Windows ModelSim does, and each match
// keeps the spelling of its directory listing; without folding it
// matches exactly, as on Linux.
func TestGlobFoldsCase(t *testing.T) {
	sim := simenv.New(simenv.Options{Dir: "/work", Files: map[string][]byte{
		"Src/alu.vhd": nil, "Src/Reg.VHD": nil, "Src/notes.txt": nil,
	}})
	dir := filepath.FromSlash("/work")
	rel := func(ms []string) []string {
		out := []string{}
		for _, m := range ms {
			out = append(out, relSlash(dir, m))
		}
		return out
	}
	for _, tc := range []struct {
		pat  string
		fold bool
		want []string
	}{
		{"Src/*.VHD", true, []string{"Src/Reg.VHD", "Src/alu.vhd"}},
		{"S*/*.vhd", true, []string{"Src/Reg.VHD", "Src/alu.vhd"}},
		{"Src/*.VHD", false, []string{"Src/Reg.VHD"}},
		{"src/*.vhd", false, []string{}},
	} {
		got := rel(glob(sim.FS, dir, tc.pat, tc.fold))
		slices.Sort(got)
		if !slices.Equal(got, tc.want) {
			t.Errorf("glob %q fold=%v = %q, want %q", tc.pat, tc.fold,
				got, tc.want)
		}
	}
}

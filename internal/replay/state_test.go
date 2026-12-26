package replay

import (
	"reflect"
	"slices"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/sim"
)

var (
	_ sim.StateAppender = (*player)(nil)
	_ sim.Sizer         = (*player)(nil)
)

// TestStateFields fails when the player gets a field that is neither
// written by AppendState nor known to be no state of the run (#74).
func TestStateFields(t *testing.T) {
	for _, c := range []struct {
		of     any
		fields []string
	}{
		// p is the plan, which does not change.
		{player{}, []string{"p", "cur", "i", "edges"}},
		// The lengths of batch and carry stand for them: they were
		// read from the trace, in batches that end at the same entries.
		{cursor{}, []string{"p", "last", "batch", "next", "nextDelta",
			"done", "carry", "at", "delta"}},
	} {
		var got []string
		ty := reflect.TypeOf(c.of)
		for f := range ty.Fields() {
			got = append(got, f.Name)
		}
		if !slices.Equal(got, c.fields) {
			t.Errorf("%s has the fields %v, want %v: write a new one in "+
				"AppendState and copy it in Clone", ty.Name(), got,
				c.fields)
		}
	}
}

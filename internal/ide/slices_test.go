package ide

import (
	"fmt"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/server"
)

// TestSlices: a task from inSlices gives the same slices however often
// they run, also after it was dropped, and a dropped one ends its work.
func TestSlices(t *testing.T) {
	const n = 5
	begun, ended := 0, 0
	task := inSlices(func(pause func(server.Report) bool) int {
		begun++
		defer func() { ended++ }()
		sum := 0
		for i := range n {
			if !pause(server.Report{Percentage: i}) {
				if pause(server.Report{}) {
					t.Error("pause went on after a drop")
				}
				return -1
			}
			sum += i
		}
		return sum
	})
	run := func(k server.Task[int]) (out string) {
		for {
			s := k.Run(0)
			if s.Done {
				return out + fmt.Sprint("= ", s.Value)
			}
			out += fmt.Sprint(s.Report.Percentage, " ")
			k = s.Next
		}
	}
	const want = "0 1 2 3 4 = 10"
	first := task.Run(0)
	first.Drop()
	first.Drop()
	if begun != 1 || ended != 1 {
		t.Fatalf("%d begun, %d ended", begun, ended)
	}
	second := first.Next.Run(0) // begins again
	if got := run(task); got != want || begun != 2 {
		t.Errorf("%s, begun %d times", got, begun)
	}
	if got := run(second.Next); got != "2 3 4 = 10" {
		t.Error(got)
	}
	if got := run(task); got != want || begun != 2 || ended != 2 {
		t.Errorf("%s, %d begun, %d ended", got, begun, ended)
	}
	second.Drop()
	if got := run(task); got != want || begun != 2 {
		t.Errorf("%s, begun %d times", got, begun)
	}
}

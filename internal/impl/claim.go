package impl

import (
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/diag"
)

// claimPrefix starts the name of the file that marks a target folder as
// in use.
const claimPrefix = ".running-"

// claim keeps other runs out of the target folder until release: two
// runs at once would read each other's netlist, and the record of one
// could then describe the bitstream of the other. When both ask at the
// same time, both may be refused, but never none.
func (f *flow) claim() (release func(), err error) {
	fsys, dir := f.Env.FS, f.abs(f.dir)
	if err := fsys.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	mine, err := fsys.WriteTemp(dir, claimPrefix, nil)
	if err != nil {
		return nil, err
	}
	release = func() { _ = fsys.Remove(mine) }
	es, err := fsys.ReadDir(dir)
	if err != nil {
		release()
		return nil, err
	}
	n := 0
	other := ""
	for _, e := range es {
		if strings.HasPrefix(e.Name(), claimPrefix) {
			n++
			if !strings.HasSuffix(mine, e.Name()) {
				other = e.Name()
			}
		}
	}
	if n > 1 {
		release()
		return nil, fail(diag.CLIOutputFailed, f.dir, "another gohard "+
			"impl builds there; if that one was killed, remove "+other)
	}
	return release, nil
}

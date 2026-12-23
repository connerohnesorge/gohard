package cli

import (
	"cmp"
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/impl"
	"github.com/connerohnesorge/gohard/v3/internal/impl/reports"
	"github.com/connerohnesorge/gohard/v3/internal/workspace"
)

// copyTime is how much later than the reports a source may be written
// and still count as the one they are about: copies of a project have
// the times in any order.
const copyTime = 10 * time.Second

// implReports is gohard impl --reports (#90): it makes the record of a
// build from the reports a vendor's tool wrote. It reads the VHDL for
// the names in them, and starts nothing.
func implReports(inv *Invocation, r *diag.Report, l config.Loaded,
	cwd string, o impl.Options,
) {
	add := func(ds ...diag.Diagnostic) {
		r.Diagnostics = append(r.Diagnostics, ds...)
	}
	var files []reports.File
	var inputs []impl.Input
	var written time.Time // when the first report was
	for _, name := range inv.Strings("reports") {
		abs, rel := rootRelative(l.Root, env.Abs(cwd,
			filepath.FromSlash(name)))
		data, err := inv.Env.FS.ReadFile(abs)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				add(diag.New(diag.CLIMissingPath, name))
			} else {
				add(workspace.Unreadable(name, err))
			}
			continue
		}
		if fi, err := inv.Env.FS.Stat(abs); err == nil &&
			(written.IsZero() || fi.ModTime().Before(written)) {
			written = fi.ModTime()
		}
		files = append(files, reports.File{Path: rel, Data: data})
		inputs = append(inputs, impl.NewInput(impl.File{Path: rel,
			Data: data, Role: impl.RoleReport}))
	}
	if hasErrors(r) {
		return
	}
	res := implAnalyze(inv, r, l, cwd).res
	if res == nil {
		return
	}
	d, err := impl.Select(res, inv.String("top"))
	if err != nil {
		add(newUsage(err.Error()))
		return
	}
	rec, err := reports.Read(files, reports.Options{Target: o.Target,
		Gohard: Version, Top: d.Top, Signals: d.Signals,
		Instances: d.Instances})
	if err != nil {
		add(newUsage(err.Error()))
		return
	}
	for _, f := range d.Files {
		in := impl.NewInput(f)
		// The reports may be about an older text of this file.
		if fi, err := inv.Env.FS.Stat(filepath.Join(l.Root,
			filepath.FromSlash(f.Path))); err != nil ||
			fi.ModTime().After(written.Add(copyTime)) {
			in.SHA256 = ""
			inv.Logf("%s was written after the reports", f.Path)
		}
		rec.Inputs = append(rec.Inputs, in)
	}
	rec.Inputs = append(rec.Inputs, inputs...)
	dir := filepath.Join(l.Root, filepath.FromSlash(impl.Dir),
		rec.Target)
	name := filepath.Join(dir, impl.RecordFile)
	if old, err := inv.Env.FS.ReadFile(name); err == nil {
		// Its other files would then be of no record.
		if was, err := impl.Unmarshal(old); err != nil ||
			was.Frontend != reports.Frontend {
			add(newUsage(impl.Dir + "/" + rec.Target + " has a build " +
				"of gohard impl; name another target with --target"))
			return
		}
	}
	data, err := impl.Marshal(rec)
	if err == nil {
		err = inv.Env.FS.MkdirAll(dir, 0o755)
	}
	if err == nil {
		err = env.WriteAtomic(inv.Env.FS, name, data, 0o644)
	}
	if err != nil {
		add(diag.New(diag.CLIOutputFailed, impl.Dir+"/"+rec.Target,
			err.Error()))
		return
	}
	for _, c := range rec.Clocks {
		if !c.Met {
			add(diag.New(diag.ImplTiming, cmp.Or(c.Signal, c.Net),
				fmt.Sprintf("%.2f", c.AchievedMHz),
				fmt.Sprintf("%.2f", c.ConstraintMHz)))
		}
	}
	inv.Logf("%s", implSummary(rec))
}

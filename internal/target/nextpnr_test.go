package target

import (
	"flag"
	"os"
	"path"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/tools/txtar"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
)

var chipdb = flag.String("chipdb", "", "folder of Apicula's "+
	"databases, to check the Gowin pin cases too")

// exceptions are the cases where GoHard and the recorded tools differ,
// with the reason. "stricter" is a file the tools accept that GoHard
// refuses; "looser" is one they refuse without an error of GoHard.
var exceptions = map[string]string{
	"gowin/unknown-pin.cst": "looser: the pins of Gowin packages " +
		"are not committed (#83); they need targets.*.chipdb",
	"gowin/pad-name-unknown.cst": "looser: as unknown-pin.cst",
}

// TestNextpnr checks the agreement #82 asks for: every constraint file
// the open tools refuse is an error of GoHard, and GoHard reports no
// error for a file they accept, but for the exceptions above.
func TestNextpnr(t *testing.T) {
	names, err := filepath.Glob("testdata/nextpnr/*.txtar")
	if err != nil || len(names) != 3 {
		t.Fatal(names, err)
	}
	used := map[string]bool{}
	for _, name := range names {
		a, err := txtar.ParseFile(name)
		if err != nil {
			t.Fatal(err)
		}
		family := strings.TrimSuffix(filepath.Base(name), ".txtar")
		files := map[string]string{}
		for _, f := range a.Files {
			files[f.Name] = string(f.Data)
		}
		res := analyze(t, files["top.vhd"])
		cfg := config.Target{Name: family, Top: "top",
			Part: map[string]string{"ice40": "iCE40UP5K-SG48",
				"ecp5":  "LFE5U-25F-6BG381C",
				"gowin": "GW1NR-LV9QN88PC6/I5"}[family]}
		if family == "gowin" {
			cfg.Family = "GW1N-9C"
			if *chipdb != "" {
				cfg.ChipDB.Path = "db"
			}
		}
		l := &Loader{Read: func(p string) ([]byte, error) {
			if p == "db" {
				return os.ReadFile(filepath.Join(*chipdb,
					"GW1N-9C.msgpack.xz"))
			}
			return []byte(files[p]), nil
		}}
		for line := range strings.Lines(files["want"]) {
			c, verdict, ok := strings.Cut(strings.TrimSpace(line), ": ")
			if !ok || line[0] == '\t' {
				continue
			}
			id := path.Join(family, c)
			t.Run(id, func(t *testing.T) {
				cfg.Constraints = []config.Folder{{Path: c}}
				if path.Ext(c) == ".sdc" {
					cfg.Constraints = append(cfg.Constraints,
						config.Folder{Path: "clean.pcf"})
				}
				tg, ds := l.Load(cfg)
				ds = append(ds, tg.Bind(res)...)
				ds = append(ds, tg.Check()...)
				var errs, all []string
				for _, d := range ds {
					all = append(all, string(d.Code)+" "+d.Message)
					if d.Severity == diag.Error {
						errs = append(errs, all[len(all)-1])
					}
				}
				differ := (verdict == "accepted") == (len(errs) > 0)
				why := exceptions[id]
				if cfg.ChipDB.Path != "" {
					why = strings.TrimPrefix(why, "looser: ")
					if !strings.HasPrefix(why, "stricter") {
						why = ""
					}
				}
				used[id] = true
				if differ != (why != "") {
					t.Errorf("tools: %s\ngohard: %s\nexception: %s",
						verdict, strings.Join(all, "\n\t"), why)
				}
			})
		}
	}
	for id := range exceptions {
		if !used[id] {
			t.Errorf("exception %s names no case", id)
		}
	}
	if len(used) < 100 {
		t.Errorf("only %d cases", len(used))
	}
}

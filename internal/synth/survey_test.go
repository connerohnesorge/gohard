package synth_test

import (
	"cmp"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/config"
	"github.com/connerohnesorge/gohard/v2/internal/diag"
	"github.com/connerohnesorge/gohard/v2/internal/elab/hier"
	"github.com/connerohnesorge/gohard/v2/internal/rtl"
	"github.com/connerohnesorge/gohard/v2/internal/sema"
	"github.com/connerohnesorge/gohard/v2/internal/synth"
)

var (
	surveySet = flag.String("survey", "",
		"lower every entity of open-logic, poc or surf")
	surveyTop = flag.String("survey.top", "", "survey this entity only")
	surveyRun = flag.Bool("survey.run", true, "simulate them too")
)

// TestSurvey lowers every entity of a library on its own, with its
// generics at their defaults or a small number, and compares each with
// the simulator. It only counts: a developer reads the reasons.
func TestSurvey(t *testing.T) {
	if *surveySet == "" {
		t.Skip("no -survey")
	}
	p := surveyed(t, *surveySet)
	p.prev = analyze(t, p)
	errs := map[string]int{}
	for _, d := range p.prev.Diagnostics {
		if d.Severity == diag.Error {
			errs[string(d.Code)+" "+d.Message]++
		}
	}
	for _, k := range slices.Sorted(maps.Keys(errs)) {
		t.Logf("%4d %s", errs[k], k)
	}
	reasons, bad := map[string][]string{}, 0
	total, lowered, same := 0, 0, 0
	var found []string // warnings and hints of what lowers
	for _, u := range p.prev.Units {
		name := string(u.Library) + "." + string(u.Name)
		if u.Kind != sema.UnitEntity || u.Duplicate || u.File.Bundled ||
			*surveyTop != "" && *surveyTop != string(u.Name) {
			continue
		}
		q := p
		skip := false
		ports := 0
		for _, d := range u.Region.Decls {
			if d.Kind == sema.DeclPort {
				ports++
			}
			if d.Kind == sema.DeclGeneric && d.Value == nil {
				g := hier.Override{Name: d.Text}
				switch d.Type.Base().Class {
				case sema.TypeInteger:
					g.Value = "8"
				case sema.TypeFloating:
					g.Value = "100.0e6"
				default:
					skip = true
				}
				q.generics = append(q.generics, g)
			}
		}
		if skip || ports == 0 {
			continue
		}
		total++
		if testing.Verbose() { // an entity may take all the memory
			fmt.Fprintln(os.Stderr, name)
		}
		d, ds := synth.Elaborate(p.prev, synth.Options{Top: name,
			Generics: q.generics})
		if d == nil {
			for _, x := range ds {
				if x.Severity == diag.Error {
					k := string(x.Code) + " " + x.Message
					reasons[k] = append(reasons[k], fmt.Sprintf(
						"%s (%s:%d)", name, x.Path, x.Line))
				}
			}
			continue
		}
		if err := rtl.Validate(d); err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		lowered++
		for _, x := range ds {
			if at := fmt.Sprintf("%s:%d: %s: %s", x.Path, x.Line, x.Code,
				x.Message); !slices.Contains(found, at) {
				found = append(found, at)
			}
		}
		if !*surveyRun {
			continue
		}
		t.Run(name, func(t *testing.T) {
			a, err := agree(t, q, d, 2, 100, 1<<40)
			if err != nil {
				t.Fatal(err)
			}
			t.Log(a.Counts)
			if a.Counts == ([4]int{}) {
				t.Skip("the simulation stops at time 0")
			}
			if a.Err() != nil {
				bad++
				t.Error(a.Err())
				return
			}
			same++
		})
	}
	keys := slices.SortedFunc(maps.Keys(reasons), func(a, b string) int {
		return cmp.Or(len(reasons[b])-len(reasons[a]), cmp.Compare(a, b))
	})
	for _, k := range keys {
		r := reasons[k]
		t.Logf("%4d %s: %s", len(r), k, strings.Join(r[:min(3, len(r))],
			", "))
	}
	slices.Sort(found)
	for _, x := range found {
		t.Log(x)
	}
	t.Logf("%s: %d entities, %d lowered, %d agree, %d do not",
		*surveySet, total, lowered, same, bad)
}

// surveyed loads a library.
func surveyed(t *testing.T, name string) project {
	t.Helper()
	p := project{lenient: true, survey: true}
	add := func(lib, dir string, skip *regexp.Regexp) {
		var names []string
		err := filepath.WalkDir(filepath.Join("../..", dir),
			func(path string, e fs.DirEntry, err error) error {
				ext := filepath.Ext(path)
				if err != nil || e.IsDir() || ext != ".vhd" &&
					ext != ".vhdl" {
					return err
				}
				f, err := filepath.Rel("../..", path)
				f = filepath.ToSlash(f)
				if skip == nil || !skip.MatchString(f) {
					names = append(names, f)
				}
				return err
			})
		if errors.Is(err, fs.ErrNotExist) {
			t.Skip(name + " is not checked out")
		}
		if err != nil {
			t.Fatal(err)
		}
		p.read(t, lib, names...)
	}
	switch name {
	case "open-logic":
		add("", "testdata/open-logic/src", regexp.MustCompile("/fix/"))
	case "poc":
		add("poc", "testdata/poc/src", regexp.MustCompile(
			`/sim/|/xil/|/alt/|_tb\.|v93|/lattice/|\.v93|altera|xilinx`))
		p.read(t, "poc",
			"testdata/poc/tb/common/project_configuration_GENERIC.vhdl")
		p.files = append(p.files, sema.Source{
			Path: "testdata/poc/src/common/local_configuration.vhdl",
			Text: []byte("package local_configuration is\n" +
				"constant LOCAL_PROJECT_DIR : string := \"/\";\n" +
				"end package;\n")})
	case "surf":
		add("surf", "testdata/surf", regexp.MustCompile(
			`/tb/|/xilinx/|/simlink/|/tests/|/dummy/|/sim/|/python/|`+
				`UltraScale|7Series|/gt|/devices/`))
	default:
		t.Fatal("unknown library " + name)
	}
	add("unisim", "testdata/stubs/xilinx/unisims", nil)
	add("unimacro", "testdata/stubs/xilinx/unimacro", nil)
	add("altera_mf", "testdata/stubs/intel/altera_mf", nil)
	if name == "surf" {
		// Delays: synthesis ignores them, a simulation does not.
		for i, f := range p.files {
			p.files[i].Text = regexp.MustCompile(` after TPD_G`).
				ReplaceAll(f.Text, nil)
		}
	}
	pre2008 := regexp.MustCompile(
		"(?s)`if VHDL_VERSION < \"2008\" then\n.*?`end if\n")
	for _, n := range []string{"misc", "arith", "unsigned", "signed"} {
		n = "std_logic_" + n + ".vhd"
		b, err := os.ReadFile("../../testdata/nvc/lib/synopsys/" + n)
		if err != nil {
			continue
		}
		p.files = append(p.files, sema.Source{Path: "synopsys/" + n,
			Text: pre2008.ReplaceAll(b, nil)})
	}
	p.libs = append(p.libs, ieeeLibrary)
	return p
}

var ieeeLibrary = config.Library{Name: "ieee",
	Folders: []config.Folder{{Path: "synopsys"}}}

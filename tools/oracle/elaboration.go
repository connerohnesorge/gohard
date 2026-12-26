package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/env"
	"github.com/connerohnesorge/gohard/v3/internal/sema"
	"github.com/connerohnesorge/gohard/v3/internal/synth"
)

// The elaboration section (#103): GHDL and NVC reject a signal of an
// unresolved type with several drivers, which shows only when a design
// is elaborated, on every design of testdata/elaboration where GoHard
// does. NVC reports some of them when the simulation starts, so the
// designs are run for no time.
//
// A line has a design, the hash of its text, and for each tool "ok" or
// "rejects" with the line it names, or 0.

const (
	elaborationDir    = "testdata/elaboration"
	elaborationHeader = "# Recorded by go run ./tools/oracle --update " +
		"elaboration\n"
)

var elaborationTools = []string{"ghdl", "nvc"}

var elaborationSection = &section{
	name: "elaboration",
	targets: func(x *ctx) ([]target, error) {
		fs, err := elaborationFiles(x)
		if err != nil || len(fs) == 0 {
			return nil, err // a repository of the oracle's own tests
		}
		return []target{{
			Ref: entryRef{List: "elaboration", Name: "drivers"},
			Dir: elaborationDir, Files: []string{"golden.txt"},
		}}, nil
	},
	record: func(x *ctx, tl *toolset, t target) ([]goldenFile, error) {
		b, err := recordElaboration(x, tl)
		return []goldenFile{{Name: t.Files[0], Data: b}}, err
	},
	check: func(x *ctx, _ target, golden []goldenFile) []string {
		return checkElaboration(x, golden[0].Data)
	},
}

func elaborationFiles(x *ctx) ([]string, error) {
	fs, err := filepath.Glob(filepath.Join(x.root,
		filepath.FromSlash(elaborationDir), "*.vhd"))
	for i := range fs {
		fs[i] = filepath.Base(fs[i])
	}
	return fs, err
}

func recordElaboration(x *ctx, tl *toolset) ([]byte, error) {
	fs, err := elaborationFiles(x)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(elaborationHeader)
	for _, n := range elaborationTools {
		t, err := tl.get(n)
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "# %s %s\n", n, t.version)
	}
	for _, f := range fs {
		text, err := readRepo(x.root, path.Join(elaborationDir, f))
		if err != nil {
			return nil, err
		}
		fmt.Fprintf(&b, "%s %x", f, sha256.Sum256(text))
		for _, n := range elaborationTools {
			t, err := tl.get(n)
			if err != nil {
				return nil, err
			}
			s, err := elaborates(t, f, text)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&b, " %s=%s", n, s)
		}
		b.WriteByte('\n')
	}
	return b.Bytes(), nil
}

// elaborates analyzes, elaborates and starts the unit top of a file.
func elaborates(t *tool, file string, text []byte) (string, error) {
	w, err := newWorkDir(map[string][]byte{file: text}, []string{file})
	if err != nil {
		return "", err
	}
	defer w.close()
	steps := [][]string{{"-a", "--std=08", file}, {"-e", "--std=08", "top"},
		{"-r", "--std=08", "top", "--stop-time=0fs"}}
	parse := parseGHDL
	if t.name == "nvc" {
		steps = [][]string{{"--std=2008", "-a", file},
			{"--std=2008", "-e", "top"},
			{"--std=2008", "-r", "top", "--stop-time=0fs"}}
		parse = parseNVC
	}
	for i, args := range steps {
		out, code, err := t.run(w.dir, args...)
		if err != nil {
			return "", err
		}
		ds := parse(out, file)
		if code == 0 && len(ds) == 0 {
			continue
		}
		if i == 0 {
			return "", fmt.Errorf("%s: %s does not analyze: %s", file,
				t.name, out)
		}
		if len(ds) == 0 {
			// GHDL names the place without "error:" at times.
			return "", fmt.Errorf("%s: %s: %s", file, t.name, out)
		}
		return fmt.Sprintf("rejects:%d", ds[0].Line), nil
	}
	return "ok", nil
}

// checkElaboration compares a recording with what GoHard says now.
func checkElaboration(x *ctx, golden []byte) []string {
	name := elaborationDir + "/golden.txt"
	text, ok := bytes.CutPrefix(golden, []byte(elaborationHeader))
	if !ok {
		return []string{name + ": not recorded by this section: " + rerun +
			" elaboration"}
	}
	fs, err := elaborationFiles(x)
	if err != nil {
		return []string{err.Error()}
	}
	var probs, seen []string
	for l := range strings.SplitSeq(strings.TrimSpace(string(text)), "\n") {
		if strings.HasPrefix(l, "#") {
			continue
		}
		f := strings.Fields(l)
		if len(f) != 2+len(elaborationTools) {
			return append(probs, name+": bad line "+l)
		}
		seen = append(seen, f[0])
		src, err := readRepo(x.root, path.Join(elaborationDir, f[0]))
		if err != nil {
			return append(probs, err.Error())
		}
		if f[1] != fmt.Sprintf("%x", sha256.Sum256(src)) {
			probs = append(probs, f[0]+": changed: "+rerun+" elaboration")
			continue
		}
		ours := "ok"
		if manySources(f[0], src) {
			ours = "rejects"
		}
		for i, n := range elaborationTools {
			v, _ := strings.CutPrefix(f[2+i], n+"=")
			if v, _, _ = strings.Cut(v, ":"); v != ours {
				probs = append(probs, fmt.Sprintf("%s: gohard %s, %s %s",
					f[0], ours, n, v))
			}
		}
	}
	if !slices.Equal(seen, fs) {
		probs = append(probs, fmt.Sprintf("%s: designs %v, want %v: %s "+
			"elaboration", name, seen, fs, rerun))
	}
	return probs
}

// manySources reports whether GoHard finds an unresolved signal with
// several drivers in the unit top of a file.
func manySources(file string, text []byte) bool {
	res := sema.Analyze(sema.Input{Config: config.Defaults(),
		Files: []sema.Source{{Path: file, Text: text}},
		Jobs:  env.Sequential{}})
	_, ds := synth.Elaborate(res, synth.Options{Top: "top"})
	return slices.ContainsFunc(append(slices.Clone(res.Diagnostics), ds...),
		func(d diag.Diagnostic) bool {
			return d.Code == diag.SemaMultipleSources
		})
}

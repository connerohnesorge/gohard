package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"strings"
)

// checkSources are the files with the checks in Go of the proofs, with the
// scripts and the commands for abc in them. The hash of a proof covers
// them, but not their comments: whoever changes a check has to record the
// proofs again.
var checkSources = []string{
	"tools/oracle/rtl_allow.go",
	"tools/oracle/rtl_equiv.go",
	"tools/oracle/rtl_given.go",
	"tools/oracle/rtl_sides.go",
	"tools/oracle/rtl_slice.go",
	"tools/oracle/rtl_unbounded.go",
	"internal/rtl/export/check.go",
	"internal/rtl/export/netlist.go",
	"internal/rtl/export/netlist.schema.json",
	"internal/rtl/export/readjson.go",
	"internal/rtl/export/readrtlil.go",
	"internal/rtl/export/rtlil.go",
}

// mutantSources are those of the mutants besides.
var mutantSources = []string{
	"tools/oracle/rtl_hunt.go",
	"tools/oracle/rtl_mutants.go",
	"tools/oracle/rtl_mutate.go",
}

// checksHash is the hash of the code of some files.
func checksHash(x *ctx, files ...string) (string, error) {
	key := "checks " + strings.Join(files, " ")
	if h, ok := x.plans[key].(string); ok {
		return h, nil
	}
	h := sha256.New()
	for _, f := range files {
		b, err := readRepo(x.root, f)
		if err == nil && strings.HasSuffix(f, ".go") {
			b, err = codeOf(b)
		}
		if err != nil {
			return "", fmt.Errorf("%s: %w", f, err)
		}
		fmt.Fprintf(h, "%s %d\n", f, len(b))
		h.Write(b)
	}
	sum := hex.EncodeToString(h.Sum(nil))
	if x.plans != nil {
		x.plans[key] = sum
	}
	return sum, nil
}

// codeOf returns Go source without its comments and line breaks.
func codeOf(src []byte) ([]byte, error) {
	set := token.NewFileSet()
	f, err := parser.ParseFile(set, "", src, parser.SkipObjectResolution)
	if err != nil {
		return nil, err
	}
	ast.Inspect(f, func(n ast.Node) bool {
		switch n := n.(type) {
		case *ast.File:
			n.Doc, n.Comments = nil, nil
		case *ast.GenDecl:
			n.Doc = nil
		case *ast.FuncDecl:
			n.Doc = nil
		case *ast.TypeSpec:
			n.Doc, n.Comment = nil, nil
		case *ast.ValueSpec:
			n.Doc, n.Comment = nil, nil
		case *ast.ImportSpec:
			n.Doc, n.Comment = nil, nil
		case *ast.Field:
			n.Doc, n.Comment = nil, nil
		}
		return true
	})
	var b bytes.Buffer
	if err := printer.Fprint(&b, set, f); err != nil {
		return nil, err
	}
	// Where lines end is no code, but in a raw string, which keeps all
	// its other text.
	return []byte(strings.Join(strings.Fields(b.String()), " ")), nil
}

// withChecks makes the hashes of the proofs cover checkSources.
func withChecks(x *ctx, runs []equivRun) ([]equivRun, error) {
	sum, err := checksHash(x, checkSources...)
	for i := range runs {
		runs[i].checks = sum
	}
	return runs, err
}

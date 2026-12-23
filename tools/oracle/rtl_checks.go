package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"go/parser"
	"go/scanner"
	"go/token"
	"strings"
)

// checkSources are the files with the checks in Go of the proofs, with the
// scripts and the commands for abc in them. The hash of a proof covers
// them, but not their comments: whoever changes a check has to record the
// proofs again. A lint finding there with the reason "recorded proofs" can
// be fixed then.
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

// codeOf returns the tokens of Go source, one in a line: all of the code
// with each letter of its strings, but no comment and no layout.
func codeOf(src []byte) ([]byte, error) {
	set := token.NewFileSet()
	if _, err := parser.ParseFile(set, "", src,
		parser.SkipObjectResolution); err != nil {
		return nil, err
	}
	var s scanner.Scanner
	s.Init(set.AddFile("", -1, len(src)), src, nil, 0)
	var b bytes.Buffer
	comma := false
	for {
		_, tok, text := s.Scan()
		if tok == token.EOF {
			return b.Bytes(), nil
		}
		// A list has a comma at its end if a line ends there.
		if comma && tok != token.RPAREN && tok != token.RBRACE {
			b.WriteString(",\n")
		}
		if comma = tok == token.COMMA; comma {
			continue
		}
		if tok == token.SEMICOLON || text == "" {
			text = tok.String()
		}
		fmt.Fprintf(&b, "%s\n", text)
	}
}

// withChecks makes the hashes of the proofs cover checkSources.
func withChecks(x *ctx, runs []equivRun) ([]equivRun, error) {
	sum, err := checksHash(x, checkSources...)
	for i := range runs {
		runs[i].checks = sum
	}
	return runs, err
}

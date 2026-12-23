package server

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env/simenv"
)

// TestExclude: the server reads no file below an exclude: folder, reads
// one that is open in the editor all the same, and rereads the project
// when the editor setting changes. A recording's header names the files
// the server reads.
func TestExclude(t *testing.T) {
	dir := filepath.FromSlash("/w")
	const cfg = "exclude: [vendor]\n"
	files := func(cfg string) map[string][]byte {
		m := map[string][]byte{
			"/w/a.vhd":        []byte("entity a is end;\n"),
			"/w/vendor/b.vhd": []byte("entity b is end;\n"),
			"/w/vendor/c.vhd": []byte("entity c is end;\n"),
		}
		if cfg != "" {
			m["/w/gohard.yaml"] = []byte(cfg)
		}
		return m
	}
	open := func(p string) string {
		return strings.Replace(openURI("file://"+p), `"x"`,
			`"entity b is end;"`, 1)
	}
	settings := func(s string) string {
		return `{"jsonrpc":"2.0","method":"workspace/didChangeConfiguration",` +
			`"params":{"settings":{"gohard":` + s + `}}}`
	}
	cases := []struct {
		name, cfg string
		msgs      []string
		want      []string
	}{
		{"none", "", nil, []string{"a.vhd", "vendor/b.vhd", "vendor/c.vhd"}},
		{"file", cfg, nil, []string{"a.vhd"}},
		{"open", cfg, []string{open("/w/vendor/b.vhd")},
			[]string{"a.vhd", "vendor/b.vhd"}},
		{"editor", "", []string{settings(`{"exclude":["vendor"]}`)},
			[]string{"a.vhd"}},
		{"editor cleared", "", []string{
			settings(`{"exclude":["vendor"]}`), settings(`{}`)},
			[]string{"a.vhd", "vendor/b.vhd", "vendor/c.vhd"}},
	}
	for _, c := range cases {
		e := simenv.New(simenv.Options{Dir: dir, Files: files(c.cfg)}).Env()
		d := NewDriver(Options{Analyzer: Nop{}, Version: "t"}, e, 1,
			func(Send) error { return nil })
		for _, m := range append([]string{`{"jsonrpc":"2.0","id":1,` +
			`"method":"initialize","params":{"rootUri":"file:///w",` +
			`"capabilities":{}}}`, initialized}, c.msgs...) {
			if err := d.Deliver([]byte(m)); err != nil {
				t.Fatal(err)
			}
		}
		var got []string
		for _, x := range d.State.Snapshot().docs {
			got = append(got, strings.TrimPrefix(x.URI, "file:///w/"))
		}
		slices.Sort(got)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: files %q, want %q", c.name, got, c.want)
		}
		if c.msgs == nil {
			h, err := SessionHeader(e, dir, "t")
			if err != nil {
				t.Fatal(err)
			}
			if len(h.Sources) != len(c.want) {
				t.Errorf("%s: header names %v, want %q", c.name,
					h.Sources, c.want)
			}
		}
	}
}

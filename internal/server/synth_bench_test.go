package server_test

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/ide"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// BenchmarkSynthesisOnSave measures #97's latency on the NEORV32 core:
// each iteration edits the architecture of one file of neorv32_cpu and
// saves at once, for every file in turn, until the synth/ diagnostics
// are published. "synth" is the part after the diagnostics of the edit:
// what a save of a text that was already checked takes.
func BenchmarkSynthesisOnSave(b *testing.B) {
	files := map[string][]byte{workDir + "/gohard.yaml": []byte(
		"libraries:\n  neorv32: [rtl]\n")}
	names, _ := filepath.Glob("../../testdata/neorv32/rtl/core/*.vhd")
	if len(names) == 0 {
		b.Skip("NEORV32 is not checked out")
	}
	var cpu []string
	for _, n := range names {
		text, err := os.ReadFile(n)
		if err != nil {
			b.Fatal(err)
		}
		p := workDir + "/rtl/" + filepath.Base(n)
		files[p] = text
		if strings.HasPrefix(filepath.Base(n), "neorv32_cpu") {
			cpu = append(cpu, p)
		}
	}
	sim := simenv.New(simenv.Options{Files: files, Dir: workDir})
	an := ide.New(ide.Options{ToolVersion: "bench"})
	d := server.NewDriver(server.Options{Analyzer: an, Synthesizer: an},
		sim.Env(), 1, func(server.Send) error { return nil })
	send := func(method string, params any) {
		m, _ := json.Marshal(map[string]any{"jsonrpc": "2.0",
			"method": method, "params": params})
		d.Push(m)
	}
	init, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
		"method": "initialize", "params": map[string]any{
			"rootUri": "file://" + workDir}})
	d.Push(init)
	send("initialized", map[string]any{})
	for _, p := range cpu {
		send("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": "file://" + p,
				"languageId": "vhdl", "version": 1,
				"text": string(files[p])}})
	}
	if err := d.Run(); err != nil {
		b.Fatal(err)
	}
	version := 1
	edit := func(p string, on bool) {
		version++
		text := files[p]
		if on {
			text = bytes.Replace(text, []byte("\nbegin\n"),
				[]byte("\nbegin\n  -- edited\n"), 1)
		}
		send("textDocument/didChange", map[string]any{
			"textDocument": map[string]any{"uri": "file://" + p,
				"version": version},
			"contentChanges": []any{map[string]any{
				"text": string(text)}}})
	}
	save := func(p string) {
		send("textDocument/didSave", map[string]any{
			"textDocument": map[string]any{"uri": "file://" + p}})
	}
	var all, synth []float64
	b.ResetTimer()
	for i := range b.N {
		p := cpu[i%len(cpu)]
		for _, on := range []bool{true, false} {
			t0 := time.Now()
			edit(p, on)
			save(p)
			if err := d.Run(); err != nil {
				b.Fatal(err)
			}
			all = append(all, float64(time.Since(t0))/1e6)
		}
		for _, on := range []bool{true, false} {
			edit(p, on)
			if err := d.Run(); err != nil {
				b.Fatal(err)
			}
			t0 := time.Now()
			save(p)
			if err := d.Run(); err != nil {
				b.Fatal(err)
			}
			synth = append(synth, float64(time.Since(t0))/1e6)
		}
	}
	b.StopTimer()
	for _, x := range []struct {
		name string
		ms   []float64
	}{{"edit+save", all}, {"synth", synth}} {
		slices.Sort(x.ms)
		b.ReportMetric(x.ms[len(x.ms)/2], x.name+"-p50-ms")
		b.ReportMetric(x.ms[(len(x.ms)*95+99)/100-1], x.name+"-p95-ms")
	}
}

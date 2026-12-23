package server_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/env/simenv"
	"github.com/connerohnesorge/gohard/v2/internal/ide"
	"github.com/connerohnesorge/gohard/v2/internal/jsonrpc2"
	"github.com/connerohnesorge/gohard/v2/internal/server"
)

// The properties of the large design of BenchmarkProofOnSave, in the
// control unit and in the core.
const (
	controlProps = `
  -- psl default clock is rising_edge(clk_i);
  -- psl p_enter : assert always (exec.state = S_TRAP_ENTER -> next (exec.state = S_RESTART)) abort (rstn_i = '0');
  -- psl p_restart : assert always (exec.state = S_RESTART -> next (exec.state = S_DISPATCH)) abort (rstn_i = '0');
  -- psl p_req : assert always (exec.state = S_MEM_REQ -> next (exec.state = S_MEM_RSP)) abort (rstn_i = '0');
  -- psl c_sleep : cover {exec.state = S_SLEEP};
`
	coreProps = `
  -- psl default clock is rising_edge(clk_i);
  -- psl m_err : assume always (dbus_rsp_i.err = '0' or dbus_rsp_i.ack = '1');
  -- psl m_wait : assume always (dbus_rsp_i.ack = '1' -> next (dbus_rsp_i.ack = '0'));
`
)

// BenchmarkProofOnSave measures formal.on_save: each iteration changes
// a comment, waits until the diagnostics are published and saves. "save"
// is the time until all properties are decided and "slice" the longest
// time in it in which the server answers nothing else.
func BenchmarkProofOnSave(b *testing.B) {
	b.Run("small", func(b *testing.B) {
		text, err := os.ReadFile("../../testdata/cli/" +
			"check-formal-refuted/in/arb.vhd")
		if err != nil {
			b.Fatal(err)
		}
		proofOnSave(b, map[string][]byte{"arb.vhd": text}, "arb.vhd")
	})
	b.Run("neorv32_cpu", func(b *testing.B) {
		const dir = "../../testdata/neorv32/rtl/core/"
		names, _ := filepath.Glob(dir + "neorv32_cpu*.vhd")
		if len(names) == 0 {
			b.Skip("NEORV32 is not checked out")
		}
		names = append(names, dir+"neorv32_package.vhd",
			dir+"neorv32_prim.vhd")
		files := map[string][]byte{}
		for _, n := range names {
			text, err := os.ReadFile(n)
			if err != nil {
				b.Fatal(err)
			}
			props := ""
			switch filepath.Base(n) {
			case "neorv32_cpu.vhd":
				props = coreProps
			case "neorv32_cpu_control.vhd":
				props = controlProps
			}
			files["rtl/"+filepath.Base(n)] = []byte(
				strings.Replace(string(text),
					"\nbegin\n", "\nbegin\n"+props, 1),
			)
		}
		proofOnSave(b, files, "rtl/neorv32_cpu_control.vhd")
	})
}

func proofOnSave(b *testing.B, project map[string][]byte, edited string) {
	b.Helper()
	files := map[string][]byte{workDir + "/gohard.yaml": []byte(
		"libraries:\n  neorv32: [rtl]\n" +
			"psl:\n  comments: true\nformal:\n  on_save: true\n")}
	if len(project) == 1 {
		files[workDir+"/gohard.yaml"] = []byte("formal:\n  on_save: true\n")
	}
	for n, text := range project {
		files[workDir+"/"+n] = text
	}
	sim := simenv.New(simenv.Options{Files: files, Dir: workDir})
	an := ide.New(ide.Options{ToolVersion: "bench"})
	said := ""
	d := server.NewDriver(server.Options{Analyzer: an, Simulator: an},
		sim.Env(), 1, func(m server.Send) error {
			if n, ok := m.Msg.(*jsonrpc2.Notification); ok &&
				n.Method == "window/logMessage" {
				said = string(n.Params)
			}
			return nil
		})
	send := func(method string, params any) {
		m, _ := json.Marshal(map[string]any{"jsonrpc": "2.0",
			"method": method, "params": params})
		d.Push(m)
	}
	run := func() (longest float64) {
		for !d.Idle() {
			t0 := b.Elapsed()
			if err := d.Step(); err != nil {
				b.Fatal(err)
			}
			longest = max(longest, float64(b.Elapsed()-t0)/1e6)
		}
		return longest
	}
	init, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1,
		"method": "initialize", "params": map[string]any{
			"rootUri": "file://" + workDir}})
	d.Push(init)
	send("initialized", map[string]any{})
	uri := "file://" + workDir + "/" + edited
	send("textDocument/didOpen", map[string]any{
		"textDocument": map[string]any{"uri": uri, "languageId": "vhdl",
			"version": 1, "text": string(project[edited])}})
	run()
	var save, slice []float64
	b.ResetTimer()
	for i := range b.N {
		send("textDocument/didChange", map[string]any{
			"textDocument": map[string]any{"uri": uri, "version": i + 2},
			"contentChanges": []any{map[string]any{
				"text": string(project[edited]) +
					strings.Repeat("-- edited\n", i%2+1)}}})
		run()
		said = ""
		t0 := b.Elapsed()
		send("textDocument/didSave", map[string]any{
			"textDocument": map[string]any{"uri": uri}})
		slice = append(slice, run())
		save = append(save, float64(b.Elapsed()-t0)/1e6)
		if !strings.Contains(said, "proved") {
			b.Fatalf("no proof: %q", said)
		}
	}
	b.StopTimer()
	b.Log(said)
	for _, x := range []struct {
		name string
		ms   []float64
	}{{"save", save}, {"slice", slice}} {
		slices.Sort(x.ms)
		b.ReportMetric(x.ms[len(x.ms)/2], x.name+"-p50-ms")
		b.ReportMetric(x.ms[(len(x.ms)*95+99)/100-1], x.name+"-p95-ms")
	}
}

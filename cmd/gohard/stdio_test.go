package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// framed is msgs as one client sends them, in one go.
func framed(msgs ...string) string {
	var b strings.Builder
	for _, m := range msgs {
		fmt.Fprintf(&b, "Content-Length: %d\r\n\r\n%s", len(m), m)
	}
	return b.String()
}

// TestClientReadsAllBeforeEnd: a message that arrived before the output
// ended is never lost, however late the test's client takes it. Here
// the reader has met the end before the first message is taken, the
// order that made TestDAPTraceCursor fail now and then with an EOF at
// disconnect.
func TestClientReadsAllBeforeEnd(t *testing.T) {
	const n = 40 // less than the client queues
	ended := func(format string) *lspClient {
		var msgs []string
		for i := range n {
			msgs = append(msgs, fmt.Sprintf(format, i+1))
		}
		c := &lspClient{t: t, out: bufio.NewReader(strings.NewReader(
			framed(msgs...))), msgs: make(chan map[string]json.
			RawMessage, n)}
		c.readAll()
		return c
	}
	d := &dapClient{io: ended(`{"type":"response","request_seq":%d}`)}
	for i := range n {
		m := d.next("response")
		if got := string(m["request_seq"]); got != strconv.Itoa(i+1) {
			t.Fatalf("response %s, want %d", got, i+1)
		}
	}
	c := ended(`{"jsonrpc":"2.0","id":%d,"result":null}`)
	c.await("the last response", func(m map[string]json.RawMessage,
	) bool {
		return string(m["id"]) == strconv.Itoa(n)
	})
	if left := c.drain(); len(left) > 0 {
		t.Errorf("left after the last response: %v", left)
	}
}

// TestLastAnswerWritten: gohard has written everything it answers when
// it exits: the response to disconnect (terminate, shutdown) and the
// events and responses before it. The client here sends the whole
// session at once and reads nothing before the process is gone, so an
// answer still queued at the exit would be missing.
func TestLastAnswerWritten(t *testing.T) {
	bin := buildGohard(t)
	dir := copyDesign(t, "assert_fail")
	debug := func(last string) []string {
		return []string{
			`{"seq":1,"type":"request","command":"initialize"}`,
			`{"seq":2,"type":"request","command":"launch",` +
				`"arguments":{"testbench":"assert_fail_tb"}}`,
			`{"seq":3,"type":"request","command":"configurationDone"}`,
			`{"seq":4,"type":"request","command":"` + last + `"}`,
			// Never read.
			`{"seq":5,"type":"request","command":"threads"}`,
		}
	}
	// The run's report is two output events, after launch's own.
	dapWant := func(last string) []string {
		return []string{"initialize", "launch", "output", "initialized",
			"configurationDone", "output", "output", "exited",
			"terminated", last}
	}
	for _, tt := range []struct {
		args, send, want []string
	}{
		{[]string{"dap"}, debug("disconnect"), dapWant("disconnect")},
		{[]string{"dap"}, debug("terminate"), dapWant("terminate")},
		{[]string{"lsp"}, []string{
			`{"jsonrpc":"2.0","id":1,"method":"initialize",` +
				`"params":{"capabilities":{}}}`,
			`{"jsonrpc":"2.0","method":"initialized","params":{}}`,
			`{"jsonrpc":"2.0","id":2,"method":"shutdown"}`,
			`{"jsonrpc":"2.0","method":"exit"}`,
		}, []string{"id 1", "id 2"}},
	} {
		t.Run(tt.args[0]+"/"+tt.want[len(tt.want)-1], func(t *testing.T) {
			// A file, as a pipe that nobody reads can fill up.
			out, err := os.Create(filepath.Join(t.TempDir(), "out"))
			if err != nil {
				t.Fatal(err)
			}
			defer out.Close()
			cmd := exec.Command(bin, tt.args...)
			cmd.Dir = dir
			cmd.Stdin = strings.NewReader(framed(tt.send...))
			cmd.Stdout = out
			if err := cmd.Run(); err != nil {
				t.Fatal(err)
			}
			if _, err := out.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			c := newLSPClient(t, nil, out)
			var got []string
			for _, m := range c.drain() {
				switch {
				case str(m, "type") == "event":
					got = append(got, str(m, "event"))
				case str(m, "type") == "response":
					got = append(got, str(m, "command"))
				case m["method"] == nil:
					got = append(got, "id "+string(m["id"]))
				}
			}
			if !slices.Equal(got, tt.want) {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

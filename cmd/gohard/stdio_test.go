package main

import (
	"bufio"
	"encoding/json"
	"fmt"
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
		if got := string(m["request_seq"]); got != fmt.Sprint(i+1) {
			t.Fatalf("response %s, want %d", got, i+1)
		}
	}
	c := ended(`{"jsonrpc":"2.0","id":%d,"result":null}`)
	c.await("the last response", func(m map[string]json.RawMessage,
	) bool {
		return string(m["id"]) == fmt.Sprint(n)
	})
	if left := c.drain(); len(left) > 0 {
		t.Errorf("left after the last response: %v", left)
	}
}

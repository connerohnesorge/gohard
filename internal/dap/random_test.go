package dap_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/env"
)

// TestRandomRequests: any sequence of requests, malformed ones and ones
// out of order included, gets one answer each, before its events, with
// rising sequence numbers, and never a panic.
func TestRandomRequests(t *testing.T) {
	cmds := []string{"launch", "setBreakpoints", "dataBreakpointInfo",
		"setDataBreakpoints", "setExceptionBreakpoints",
		"exceptionInfo", "evaluate", "gohard/why", "gohard/goto",
		"configurationDone", "threads", "stackTrace", "scopes",
		"variables", "source", "continue", "next", "stepIn", "stepOut",
		"stepBack", "reverseContinue", "initialize", "zz"}
	const broken = `{"frameId":`
	args := []string{broken, ``, `null`, `[]`, `3`, `{}`,
		`{"threadId":-1,"frameId":-9223372036854775808}`,
		`{"variablesReference":9223372036854775807,"name":"n"}`,
		`{"variablesReference":2,"name":"n"}`,
		`{"variablesReference":1,"name":"n"}`,
		`{"frameId":1,"threadId":1,"signal":"n","depth":99999999}`,
		`{"signal":"n(9)","statement":99999999,"time":"x"}`,
		`{"signal":"","time":"30 ns","delta":4294967295}`,
		`{"time":"0 fs"}`, `{"statement":-4}`, `{"time":"-3 ns"}`,
		`{"granularity":"delta"}`, `{"granularity":"process"}`,
		`{"granularity":"time"}`, `{"granularity":7}`,
		`{"startFrame":-5,"levels":-1,"threadId":2}`,
		`{"filters":["note","glitch","race"]}`, `{"filters":null}`,
		`{"source":{"path":"tb.vhd"},"breakpoints":[{"line":19},` +
			`{"line":-1},{"line":27}]}`,
		`{"source":{"path":"../x"},"lines":[1]}`,
		`{"breakpoints":[{"dataId":"signal:tb.n"},` +
			`{"dataId":"signal:"},{"dataId":"when:"},` +
			`{"dataId":"when:\"tb.q\":n = 3"},{"dataId":"when:\""}]}`,
		`{"breakpoints":[{"dataId":"when:\"a.b.c\":odd'event"},` +
			`{"dataId":"signal:tb.n(0)","condition":"= '1'"}]}`}
	for _, e := range []string{"help", "why", "why n", "cone n 99",
		"watch", "watch n = 3", "watch when n > 1", "watch when",
		"watch = 3", "unwatch", "unwatch 1", "granularity",
		"granularity time", "granularity statement", "step", "back",
		"step process", "back delta", "goto 5", "goto 99999999999",
		"goto -1", "at", "at 20 ns 1", "at 1 zz", "start", "end",
		"fork", "fork =", "fork n = 5, odd = '1'", "fork n = ''",
		"fork n = \"", "fork n(0) = '1'", "n(", "n()", "n(0", "'",
		"\\", "seen", "watch n -", "watch when is_x(", "watch when (",
		"watch when n -", "watch when has(n,", "watch when n(1",
		"watch when 3 - n"} {
		for _, c := range []string{"repl", "hover"} {
			b, _ := json.Marshal(map[string]any{"expression": e,
				"context": c, "frameId": 1})
			args = append(args, string(b))
		}
	}
	for w := range uint64(40) {
		rng := &env.SplitMix64{State: w}
		a := obj{"stopAtEnd": w%3 == 0, "stopOnEntry": w%2 == 0}
		if w%4 == 1 {
			a["trace"] = "x.trace"
		}
		c := newClient(t, a)
		if w%8 != 0 {
			c.ok("configurationDone", obj{})
		}
		seq := 0
		for i := range 120 {
			cmd := cmds[env.Intn(rng, len(cmds))]
			if env.Intn(rng, 3) == 0 {
				cmd = "evaluate"
			}
			arg := args[env.Intn(rng, len(args))]
			body := `{"seq":1000,"type":"request","command":"` + cmd +
				`"`
			if arg != "" {
				body += `,"arguments":` + arg
			}
			ms := c.s.Handle([]byte(body + "}"))
			if arg == broken {
				continue // no message at all
			}
			if len(ms) == 0 {
				t.Fatalf("walk %d, %d: no answer to %s", w, i, body)
			}
			term := false
			for k, m := range ms {
				var x struct {
					Seq, RequestSeq int
					Type, Event     string
				}
				if err := json.Unmarshal(m, &x); err != nil {
					t.Fatal(err)
				}
				if (k == 0) != (x.Type == "response") || seq > 0 &&
					x.Seq != seq+1 || term {
					t.Fatalf("walk %d, %d: %s: message %d %s", w, i,
						body, k, m)
				}
				seq, term = x.Seq, x.Event == "terminated"
			}
			last := string(ms[len(ms)-1])
			if strings.Contains(string(ms[0]), `"success":true`) &&
				(cmd == "continue" || strings.HasPrefix(cmd, "step") ||
					cmd == "next" || cmd == "gohard/goto") &&
				!strings.Contains(last, `"stopped"`) &&
				!strings.Contains(last, `"terminated"`) {
				t.Fatalf("walk %d, %d: %s: ends with %s", w, i, body,
					last)
			}
		}
	}
}

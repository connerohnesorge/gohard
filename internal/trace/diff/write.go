package diff

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v3/internal/config"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// MarshalText writes k as its name.
func (k Kind) MarshalText() ([]byte, error) { return []byte(k.String()), nil }

func when(t trace.Time) string {
	if t == 0 {
		return "0 fs"
	}
	return config.Time(t).String()
}

// listed is how many names a list in Text has at most.
const listed = 10

// Text is the report for people; a and b name the traces.
func (r *Report) Text(a, b string) string {
	var s strings.Builder
	line := func(f string, args ...any) {
		fmt.Fprintf(&s, f+"\n", args...)
	}
	n := fmt.Sprintf("%d signals", r.Signals)
	if r.Signals == 1 {
		n = "1 signal"
	}
	if r.SamplesA+r.SamplesB > 0 {
		n += fmt.Sprintf(" at %d clock edges", min(r.SamplesA, r.SamplesB))
	}
	switch {
	case r.Same():
		line("same: %s compared (%s)", n, r.Mode)
	case r.Truncated && len(r.Divergences) == 1:
		line("differs (%s); the first difference:", r.Mode)
	default:
		line("differs (%s): %d differences", r.Mode, len(r.Divergences))
	}
	for i := range r.Divergences {
		r.text(&s, &r.Divergences[i])
	}
	if !r.Same() {
		line("a is %s", a)
		line("b is %s", b)
	}
	list := func(head string, names []string) {
		if len(names) == 0 {
			return
		}
		line("%s (%d):", head, len(names))
		for i, x := range names {
			if i == listed {
				line("  and %d more", len(names)-i)
				break
			}
			line("  %s", x)
		}
	}
	list("only in "+a, r.OnlyA)
	list("only in "+b, r.OnlyB)
	var sk []string
	for _, x := range r.Skipped {
		sk = append(sk, x.A+", "+x.B+": "+x.Reason)
	}
	list("not compared", sk)
	return s.String()
}

func (r *Report) text(s *strings.Builder, d *Divergence) {
	at := when(d.Time)
	if d.Kind == End {
		fmt.Fprintf(s, "%s: one trace ends (a at %s, b at %s)\n", at,
			when(d.A.Time), when(d.B.Time))
		return
	}
	if d.Kind == Only {
		if x := d.A.Signal; x != "" {
			fmt.Fprintf(s, "only in a: %s\n", x)
		} else {
			fmt.Fprintf(s, "only in b: %s\n", d.B.Signal)
		}
		return
	}
	if d.Kind == Width {
		what := d.A.Signal
		if d.B.Signal != what {
			what += " and " + d.B.Signal
		}
		fmt.Fprintf(s, "%s: the widths differ (a %s, b %s)\n", what,
			d.A.Value, d.B.Value)
		return
	}
	if r.Mode == Exact {
		at += fmt.Sprintf(" delta %d", d.Delta)
	}
	if r.SamplesA+r.SamplesB > 0 {
		at += fmt.Sprintf(" (edge %d)", d.Sample)
	}
	what := d.A.Signal
	switch {
	case d.Kind == Event:
		what = "event"
	case what == "":
		what = d.B.Signal
	case d.B.Signal != "" && d.B.Signal != what:
		what += " and " + d.B.Signal
	}
	if d.Approx {
		what += " (approximate name)"
	}
	fmt.Fprintf(s, "%s: %s\n", at, what)
	for i, x := range []*Side{&d.A, &d.B} {
		v := x.Value
		if v == "" {
			v = "nothing"
		}
		fmt.Fprintf(s, "  %c: %s", 'a'+i, v)
		if x.Process != "" {
			fmt.Fprintf(s, " from %s", x.Process)
		}
		if x.Src != "" {
			fmt.Fprintf(s, " (%s)", x.Src)
		}
		if x.Modeled {
			s.WriteString(", modeled")
		}
		if x.Value != "" && r.Mode != Exact {
			fmt.Fprintf(s, " since %s delta %d", when(x.Time), x.Delta)
		}
		s.WriteByte('\n')
	}
}

type jsonSide struct {
	Signal  string     `json:"signal,omitempty"`
	Value   string     `json:"value,omitempty"`
	Time    trace.Time `json:"time_fs"`
	Delta   uint32     `json:"delta"`
	Process string     `json:"process,omitempty"`
	Src     string     `json:"src,omitempty"`
	Modeled bool       `json:"modeled,omitempty"`
}

type jsonDivergence struct {
	Kind   Kind       `json:"kind"`
	Time   trace.Time `json:"time_fs"`
	Delta  uint32     `json:"delta"`
	Sample *uint64    `json:"sample,omitempty"`
	Approx bool       `json:"approximate,omitempty"`
	A      jsonSide   `json:"a"`
	B      jsonSide   `json:"b"`
}

type jsonSkip struct {
	A      string `json:"a"`
	B      string `json:"b"`
	Reason string `json:"reason"`
}

type jsonReport struct {
	Schema      int              `json:"schema"`
	Mode        string           `json:"mode"`
	A           string           `json:"a"`
	B           string           `json:"b"`
	Same        bool             `json:"same"`
	Truncated   bool             `json:"truncated"`
	Divergences []jsonDivergence `json:"divergences"`
	Signals     int              `json:"signals"`
	SamplesA    uint64           `json:"samples_a,omitempty"`
	SamplesB    uint64           `json:"samples_b,omitempty"`
	EndA        trace.Time       `json:"end_a_fs"`
	EndB        trace.Time       `json:"end_b_fs"`
	OnlyA       []string         `json:"only_a"`
	OnlyB       []string         `json:"only_b"`
	Skipped     []jsonSkip       `json:"skipped"`
}

// JSON is the report for programs, schema 1; a and b name the traces.
func (r *Report) JSON(a, b string) ([]byte, error) {
	x := jsonReport{Schema: 1, Mode: r.Mode.String(), A: a, B: b,
		Same: r.Same(), Truncated: r.Truncated, Signals: r.Signals,
		SamplesA: r.SamplesA, SamplesB: r.SamplesB, EndA: r.EndA,
		EndB: r.EndB, Divergences: []jsonDivergence{},
		OnlyA: append([]string{}, r.OnlyA...),
		OnlyB: append([]string{}, r.OnlyB...), Skipped: []jsonSkip{}}
	for _, d := range r.Divergences {
		y := jsonDivergence{Kind: d.Kind, Time: d.Time, Delta: d.Delta,
			Approx: d.Approx, A: jsonSide(d.A), B: jsonSide(d.B)}
		if r.SamplesA+r.SamplesB > 0 {
			y.Sample = &d.Sample
		}
		x.Divergences = append(x.Divergences, y)
	}
	for _, s := range r.Skipped {
		x.Skipped = append(x.Skipped, jsonSkip(s))
	}
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	err := e.Encode(x)
	return buf.Bytes(), err
}

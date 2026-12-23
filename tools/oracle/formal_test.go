package main

import (
	"strings"
	"testing"
)

func TestAgree(t *testing.T) {
	for _, c := range []struct {
		ours, theirs string
		steps, want  bool
	}{
		{"never", "never", true, true},
		{"never", "at 3", true, false},
		{"never", "within 12", true, true},
		{"at 3", "at 3", true, true},
		{"at 3", "at 4", true, false},
		{"at 3", "at 4", false, true},
		{"at 3", "never", false, false},
		{"at 3", "within 12", true, false},
		{"at 13", "within 12", true, true},
		{"at 13", "within x", true, false},
		{"live", "never", true, true},
		{"live", "at 2", true, false},
		{"unknown", "unknown", true, false},
	} {
		if got := agree(c.ours, c.theirs, c.steps); got != c.want {
			t.Errorf("agree(%q, %q, %v) = %v", c.ours, c.theirs, c.steps,
				got)
		}
	}
}

func TestFormalProblem(t *testing.T) {
	says := []string{"never", "within 12", "at 1"}
	if s := formalProblem("d", "p", "never", says); s == "" {
		t.Error("a wrong answer of sby passes")
	}
	formalDiffer["d/p"] = "for this test"
	defer delete(formalDiffer, "d/p")
	if s := formalProblem("d", "p", "never", says); s != "" {
		t.Errorf("a known difference: %s", s)
	}
	says[2] = "never"
	if s := formalProblem("d", "p", "never", says); s == "" {
		t.Error("a difference that is gone passes")
	}
	says[0] = "at 1"
	if s := formalProblem("d", "p", "never", says); s == "" {
		t.Error("a known difference of sby excuses abc")
	}
	if s := formalProblem("d", "q", "unknown", says); s == "" {
		t.Error("an unknown property passes")
	}
}

// TestCheckFormal: a recording is stale once the design, an export or a
// verdict changes.
func TestCheckFormal(t *testing.T) {
	cs := randomFormal()[:1]
	r, err := cs[0].run()
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	b.WriteString("design " + cs[0].name + " " + r.hash() + "\n")
	first := ""
	for i := range r.res.Props {
		v := formalVerdict(&r.res.Props[i])
		line := strings.Join([]string{r.res.Props[i].Name, v, v, v, "-"},
			" | ")
		if first == "" && strings.Contains(line, "at ") {
			first = line
		}
		b.WriteString(line + "\n")
	}
	good := b.String()
	if p := checkFormal(cs, []byte(good)); len(p) > 0 || first == "" {
		t.Fatal(p, first)
	}
	for _, bad := range []string{
		"", good + "more\n",
		strings.Replace(good, r.hash(), strings.Repeat("0", 64), 1),
		strings.Replace(good, first+"\n", "", 1),
		strings.Replace(good, first, strings.Replace(first, "at ",
			"at 1", 1), 1),
		strings.Replace(good, first, first[:strings.LastIndex(first,
			" | at")]+" | never | -", 1),
	} {
		if len(checkFormal(cs, []byte(bad))) == 0 {
			t.Errorf("no problem with\n%s", bad)
		}
	}
}

// A counter from 1 that is bad at 3 and held below its input.
const btor2Counter = `; a comment
1 sort bitvec 2
2 state 1 n
3 one 1
4 init 1 2 3
5 add 1 2 3
6 next 1 2 5
7 constd 1 3
8 sort bitvec 1
9 eq 8 2 7
10 bad 9 three ; the end
11 input 1 x
12 ulte 8 2 11
13 constraint 12
`

func TestUnroll(t *testing.T) {
	u, err := parseBTOR2([]byte(btor2Counter))
	if err != nil {
		t.Fatal(err)
	}
	got, err := u.unroll(0, 1)
	if err != nil {
		t.Fatal(err)
	}
	const want = `1 sort bitvec 1
2 sort bitvec 2
3 one 2
4 input 2
5 ulte 1 3 4
6 constraint 5
7 add 2 3 3
8 input 2
9 ulte 1 7 8
10 constraint 9
11 constd 2 3
12 eq 1 7 11
13 constraint 12
`
	if string(got) != want {
		t.Errorf("got\n%s", got)
	}
	if _, err := u.unroll(1, 0); err == nil {
		t.Error("a missing property is no error")
	}
	for _, bad := range []string{"x sort bitvec 1", "1 sort",
		"4 init 1 2"} {
		if _, err := parseBTOR2([]byte(bad)); err == nil {
			t.Errorf("%q is no error", bad)
		}
	}
	u, err = parseBTOR2([]byte("1 sort bitvec 1\n3 bad 2\n"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := u.unroll(0, 0); err == nil {
		t.Error("a missing node is no error")
	}
}

func TestGHDLChecks(t *testing.T) {
	const text = `  (* src="d.vhd:42.3" *) always @(posedge clk or posedge rst)
    if (rst)
      n37 <= 3'b001;
    else
      n37 <= n45;
  (* src="d.vhd:42.3" *) always @*
    if (!n47)
      $fatal(1, "assertion failure delay");
  (* src="d.vhd:42.3" *) always @*
    if (!n48)
      $fatal(1, "assertion(cover) failure delay_cover");
  hit: assert n9 = '1' severity note; --  cover
endmodule
`
	tl := &tool{name: "ghdl", fake: func(string, []string) (string, int) {
		return "note\nmodule d\n" + text, 0
	}}
	w, err := newWorkDir(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer w.close()
	n, err := formalCase{name: "d"}.ghdl(tl, w)
	if err != nil {
		t.Fatal(err)
	}
	if len(n.nets) != 2 || n.nets["delay"] != "n47" ||
		n.nets["hit"] != "n9" {
		t.Errorf("nets %v", n.nets)
	}
	if !strings.Contains(n.text, "  initial\n    n37 <= 3'b001;\n") ||
		strings.Contains(n.text, "assert") {
		t.Errorf("text:\n%s", n.text)
	}
}

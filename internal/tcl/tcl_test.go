package tcl

import (
	"strings"
	"testing"
)

func TestSplit(t *testing.T) {
	src := "# c ; d\na {b c}d \"x\\ty\" ; e $v [f [g h]]\\\n  i\n"
	cmds, err := Split([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, c := range cmds {
		for _, w := range c.Words {
			s := src[w.Off:w.End] + "=" + w.Text
			if w.Subst {
				s += "!"
			}
			got = append(got, s)
		}
		got = append(got, ";")
	}
	want := "a=a|{b c}=b cd|\"x\\ty\"=x\ty|;|e=e|$v=$v!|" +
		"[f [g h]]=[f [g h]]!|i=i|;"
	if g := strings.Join(got, "|"); g != want {
		t.Errorf("got  %s\nwant %s", g, want)
	}
	for in, reason := range map[string]string{"a\nb {c": "{",
		"a\nb \"c": "\"", "a\nb [c": "["} {
		cmds, err := Split([]byte(in))
		if err == nil || len(cmds) != 1 || err.Off != 4 ||
			err.Reason != "unterminated "+reason {
			t.Errorf("%q: %v, %+v", in, cmds, err)
		}
	}
	cmds, err = SplitRange([]byte(src), 8, 15)
	if err != nil || len(cmds) != 1 || cmds[0].Off != 8 ||
		cmds[0].Words[1].Off != 10 {
		t.Errorf("range: %+v, %v", cmds, err)
	}
}

func TestList(t *testing.T) {
	ws, ok := List([]byte(" a {b c}\n\"d e\" "))
	if !ok || len(ws) != 3 || ws[1].Text != "b c" ||
		ws[2].Text != "d e" {
		t.Errorf("%+v, %v", ws, ok)
	}
	for _, in := range []string{"a $b", "[a]", "a;b", "{a"} {
		if _, ok := List([]byte(in)); ok {
			t.Errorf("%q is read", in)
		}
	}
}

func FuzzSplit(f *testing.F) {
	f.Add("a {b} \"c\" [d]\\\ne ; # f\n")
	f.Fuzz(func(t *testing.T, src string) {
		cmds, err := Split([]byte(src))
		at := 0
		for _, c := range cmds {
			for _, w := range c.Words {
				if w.Off < at || w.End <= w.Off || w.End > len(src) {
					t.Fatalf("word %+v after %d", w, at)
				}
				at = w.End
			}
		}
		if err != nil && (err.Off < at || err.Off >= len(src)) {
			t.Fatalf("error at %d after %d", err.Off, at)
		}
		List([]byte(src))
	})
}

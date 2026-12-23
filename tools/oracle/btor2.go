package main

import (
	"bytes"
	"fmt"
	"strconv"
	"strings"
)

// btor2 is a BTOR2 file, read without any of GoHard's code, to be
// unrolled into one without states.
type btor2 struct {
	lines map[int][]string // by node: the words after the number
	init  map[int]int      // state to value
	next  map[int]int
	bad   []int
	holds []int // constraints
}

func parseBTOR2(data []byte) (*btor2, error) {
	u := &btor2{lines: map[int][]string{}, init: map[int]int{},
		next: map[int]int{}}
	for l := range strings.SplitSeq(string(data), "\n") {
		l, _, _ = strings.Cut(l, ";")
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		var n []int
		for _, s := range f {
			i, _ := strconv.Atoi(s)
			n = append(n, i)
		}
		if n[0] < 1 || len(f) < 3 {
			return nil, fmt.Errorf("btor2: bad line %q", l)
		}
		switch f[1] {
		case "init", "next":
			if len(f) < 5 {
				return nil, fmt.Errorf("btor2: bad line %q", l)
			}
			if f[1] == "init" {
				u.init[n[3]] = n[4]
			} else {
				u.next[n[3]] = n[4]
			}
		case "bad":
			u.bad = append(u.bad, n[2])
		case "constraint":
			u.holds = append(u.holds, n[2])
		case "output":
		case "justice", "fair":
			// About runs without an end.
		default:
			u.lines[n[0]] = f[1:]
		}
	}
	return u, nil
}

// raw is the number of words at the end of an operator that are no
// nodes.
var btor2Raw = map[string]int{"slice": 2, "uext": 1, "sext": 1,
	"const": 1, "constd": 1, "consth": 1}

// unroll returns a file that is satisfiable if step k is the first or a
// later one to reach a bad state.
func (u *btor2) unroll(prop, k int) ([]byte, error) {
	if prop >= len(u.bad) {
		return nil, fmt.Errorf("btor2: no bad state %d", prop)
	}
	type at struct{ node, step int }
	var b bytes.Buffer
	done, count := map[at]int{}, 0
	var fail error
	line := func(words ...string) int {
		count++
		fmt.Fprintln(&b, count, strings.Join(words, " "))
		return count
	}
	var emit func(n, step int) int
	emit = func(n, step int) int {
		if n < 0 {
			return -emit(-n, step)
		}
		f := u.lines[n]
		if len(f) == 0 {
			fail = fmt.Errorf("btor2: no node %d", n)
			return 0
		}
		if f[0] == "sort" {
			step = 0
		}
		if id, ok := done[at{n, step}]; ok {
			return id
		}
		var id int
		num := func(i int) int {
			v, err := strconv.Atoi(f[i])
			if err != nil {
				fail = fmt.Errorf("btor2: node %d: bad %q", n, f[i])
			}
			return v
		}
		switch f[0] {
		case "sort":
			if f[1] == "array" {
				id = line("sort", "array", strconv.Itoa(emit(num(2), 0)),
					strconv.Itoa(emit(num(3), 0)))
			} else {
				id = line("sort", f[1], f[2])
			}
		case "state":
			v, ok := u.init[n]
			from := 0
			if step > 0 {
				v, ok = u.next[n]
				from = step - 1
			}
			if ok {
				id = emit(v, from)
				break
			}
			fallthrough
		case "input":
			id = line("input", strconv.Itoa(emit(num(1), 0)))
		default:
			w := []string{f[0]}
			for i := 1; i < len(f); i++ {
				if i >= len(f)-btor2Raw[f[0]] {
					w = append(w, f[i])
				} else {
					w = append(w, strconv.Itoa(emit(num(i), step)))
				}
			}
			id = line(w...)
		}
		done[at{n, step}] = id
		return id
	}
	for s := range k + 1 {
		for _, c := range u.holds {
			id := emit(c, s)
			line("constraint", strconv.Itoa(id))
		}
	}
	id := emit(u.bad[prop], k)
	line("constraint", strconv.Itoa(id))
	return b.Bytes(), fail
}

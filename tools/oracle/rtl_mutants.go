package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// The mutants target of the rtl section runs the proofs on sides with one
// change each (rtl_mutate.go), those that the list of rtl_allow.go lets
// through; `go test` checks what it must refuse. Every line of the
// recording ends with one of
//
//	refuted   the solver found the difference
//	stopped   a check of the scripts or of rtl_given.go did not hold
//	proved    the change does nothing, for the reason that follows or
//	          that rtl_reasons.go has
//	undecided the solver gave no answer in mutantLimit: not a pass.
//	          rtl_reasons.go says what is known about it
//
// A mutant that is proved without a reason is a problem of the check.

// mutantLimit is how many seconds of a processor a tool gets, about three
// times what the longest proof takes.
const mutantLimit = 900

// mutantSide is a side of one of the six proofs.
type mutantSide struct {
	proof, side string
	// times is how many mutants of a kind the solver gets.
	times int
}

var mutantSides = []mutantSide{
	{"bram ghdl>gohard", "bram ghdl", 2},
	{"bram ghdl>gohard", "bram ir", 2},
	{"bram gohard>netlist", "bram ir", 2},
	{"bram gohard>netlist", "bram netlist", 3},
	{"macc ghdl>gohard", "macc ghdl", 2},
	{"macc ghdl>gohard", "macc ir", 2},
	{"macc gohard>netlist", "macc ir", 1},
	{"macc gohard>netlist", "macc netlist", 1},
	{"soc ghdl>gohard", "soc ghdl", 1},
	{"soc ghdl>gohard", "soc ir", 1},
	{"soc gohard>netlist", "soc ir", 1},
	{"soc gohard>netlist", "soc netlist", 1},
}

// mutantHunt looks for a fault that the proof of the system leaves open: a
// store of the program needs some 20 clock cycles to get to the bus. That
// is done on what is left of the miter without its equal signals.
const mutantHunt = "read miter.aig; scorr; dc2; scorr -F 4; orpos; " +
	"bmc3 -F 24; print_status"

// A prover runs one of the six proofs with a change to a side.
type prover func(edit func(side string, text []byte) ([]byte, error)) (
	string, error)

func provers(x *ctx, tl *toolset) (map[string]prover, error) {
	ps, err := unboundedProofs(x)
	if err != nil {
		return nil, err
	}
	out := map[string]prover{}
	for _, p := range ps {
		out[p.name] = func(edit func(string, []byte) ([]byte, error)) (
			string, error) {
			v, _, err := p.run(&proofRun{tl: tl, edit: edit,
				hunt: mutantHunt})
			return v, err
		}
	}
	rs, err := sliceRuns(x)
	if err != nil {
		return nil, err
	}
	yosys, err := tl.get("yosys")
	if err != nil {
		return nil, err
	}
	sby, err := tl.get("sby")
	if err != nil {
		return nil, err
	}
	for _, r := range rs {
		out[r.name] = func(edit func(string, []byte) ([]byte, error)) (
			string, error) {
			return proveEquiv(r, yosys, sby, &proofRun{edit: edit})
		}
	}
	return out, nil
}

// outcome turns what a proof of a mutant gave into a word of the
// recording. why is the reason that the generator has, if any.
func outcome(verdict, why string, err error) (string, error) {
	var no *refusal
	switch {
	case errors.As(err, &no):
		return "", fmt.Errorf("the list refuses it only now: %w", err)
	case errors.Is(err, errLimit), err != nil &&
		noAnswer.MatchString(err.Error()):
		return "undecided", nil
	case err != nil:
		line := strings.TrimSpace(err.Error())
		if i := strings.Index(line, "ERROR: "); i >= 0 {
			line = line[i:] // behind the warnings
		}
		line, _, _ = strings.Cut(line, "\n")
		// Where the tools are installed is no result.
		return "stopped: " + storePath.ReplaceAllString(line, ""), nil
	case verdict == "FAIL":
		return "refuted", nil
	case why != "":
		return "proved: " + why, nil
	}
	return "proved", nil
}

// noAnswer is an error of a solver that ended without a verdict.
var noAnswer = regexp.MustCompile(`^(yosys-abc|z3): |` +
	`^sby: [\s\S]*(UNKNOWN|TIMEOUT)`)

var storePath = regexp.MustCompile(`/\S*/share/yosys/`)

func recordMutants(x *ctx, _ *toolset) ([]byte, error) {
	if !x.fpga("soc").present(x) {
		return nil, errors.New("the submodule testdata/neorv32 is " +
			"not checked out")
	}
	tl := &toolset{limit: mutantLimit}
	// Both workers read the set, so it is filled here.
	for _, n := range []string{"yosys", "sby", "z3", "ghdl"} {
		if _, err := tl.get(n); err != nil {
			return nil, err
		}
	}
	run, err := provers(x, tl)
	if err != nil {
		return nil, err
	}
	var b bytes.Buffer
	b.WriteString(rtlHeader)
	sum, err := mutantsHash(x)
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(&b, "# proof, side: change: place: outcome\nsources %s\n",
		sum)
	// Two at a time: a side has its lines in one piece.
	parts := make([]string, len(mutantSides))
	errs := make([]error, len(mutantSides))
	var wait sync.WaitGroup
	next := make(chan int)
	for range 2 {
		wait.Go(func() {
			for i := range next {
				s := mutantSides[i]
				parts[i], errs[i] = s.record(run[s.proof])
			}
		})
	}
	for i := range mutantSides {
		next <- i
	}
	close(next)
	wait.Wait()
	for _, p := range parts {
		b.WriteString(p)
	}
	return b.Bytes(), errors.Join(errs...)
}

// record gives a proof the mutants of a side.
func (s mutantSide) record(run prover) (string, error) {
	var b strings.Builder
	var base []byte
	one := func(kind, what, why string, text []byte) error {
		verdict, err := run(func(side string, old []byte) ([]byte,
			error) {
			if side != s.side {
				return old, nil
			}
			if base == nil { // the first run changes nothing
				base = old
				return again(side, old)
			}
			return text, nil
		})
		got, err := outcome(verdict, why, err)
		line := fmt.Sprintf("%s, %s: %s: %s: %s", s.proof, s.side, kind,
			what, got)
		if err != nil {
			return fmt.Errorf("%s%w", line, err)
		}
		fmt.Fprintln(&b, line)
		fmt.Fprintln(os.Stderr, line)
		return nil
	}
	if err := one("none", "all of it", "", nil); err != nil {
		return "", err
	}
	if base == nil {
		return "", fmt.Errorf("%s has no side %s", s.proof, s.side)
	}
	for _, k := range mutations {
		if k.refused {
			continue
		}
		left := s.times
		if kindReasons[k.kind] != "" {
			left = 1
		}
		done := map[string]bool{}
		for i := 0; left > 0 && i < 40; i++ {
			what, text, why, err := mutate(s.side, base, k, i)
			if err != nil {
				return "", err
			}
			if what == "" {
				break
			}
			if done[what] || allowedText(s.side, text) != nil {
				continue
			}
			done[what] = true
			if err := one(k.kind, what, why, text); err != nil {
				return "", err
			}
			left--
		}
	}
	return b.String(), nil
}

// again is a side as the reader of the list has it.
func again(side string, text []byte) ([]byte, error) {
	_, out, _, err := mutate(side, text, mutation{kind: "none",
		do: func(*mutator) string { return "nothing" }}, 0)
	return out, err
}

// allowedText holds the text of a side to the list.
func allowedText(name string, text []byte) error {
	file := "gohard.il"
	if strings.HasSuffix(name, "netlist") {
		file = "good.json"
	}
	n, err := readSide(file, text, strings.HasSuffix(name, " ir"))
	if err == nil {
		err = sides[name].allowed(n)
	}
	return err
}

// mutantsHash covers the code and the proofs without their faults.
func mutantsHash(x *ctx) (string, error) {
	sum, err := checksHash(x, mutantSources...)
	if err != nil {
		return "", err
	}
	ps, err := unboundedProofs(x)
	if err != nil {
		return "", err
	}
	rs, err := sliceRuns(x)
	if err != nil {
		return "", err
	}
	for _, p := range ps {
		rs = append(rs, p.equivRun)
	}
	h := sha256.New()
	fmt.Fprintln(h, sum)
	for _, r := range rs {
		if r.want == "PASS" {
			fmt.Fprintln(h, r.name, r.hash())
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// checkMutants checks that each side has its mutants and each of them an
// end.
func checkMutants(x *ctx, data []byte) []string {
	sum, err := mutantsHash(x)
	if err != nil {
		return []string{err.Error()}
	}
	lines := recordedLines(data)
	if len(lines) == 0 || lines[0] != "sources "+sum {
		return []string{"the mutants are of other checks or designs: " +
			rerun + " rtl"}
	}
	var probs []string
	seen := map[string]int{}
	for _, l := range lines[1:] {
		i := slices.IndexFunc(mutantSides, func(s mutantSide) bool {
			return strings.HasPrefix(l, s.proof+", "+s.side+": ")
		})
		if i >= 0 {
			seen[mutantSides[i].proof+mutantSides[i].side]++
		}
		if (strings.HasSuffix(l, ": proved") ||
			strings.HasSuffix(l, ": undecided")) && reasonOf(l) == "" {
			probs = append(probs, l+", and nobody said why")
			continue
		}
		ok := strings.HasSuffix(l, ": proved") ||
			strings.Contains(l, ": proved: ") ||
			strings.Contains(l, ": stopped: ") ||
			strings.HasSuffix(l, ": refuted") ||
			strings.HasSuffix(l, ": undecided")
		if i < 0 || !ok {
			probs = append(probs, fmt.Sprintf("%q: %s rtl", l, rerun))
		}
	}
	for _, s := range mutantSides {
		if seen[s.proof+s.side] < 5 {
			probs = append(probs, fmt.Sprintf("%s has %d mutants of %s: "+
				"%s rtl", s.proof, seen[s.proof+s.side], s.side, rerun))
		}
	}
	return probs
}

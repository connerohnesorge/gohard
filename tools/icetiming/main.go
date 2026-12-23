// Command icetiming writes the delays that internal/techmap/ice40 needs
// (#99) from the timing files of Project IceStorm, the database that
// nextpnr's own is built from:
//
//	go run ./tools/icetiming [-o internal/techmap/ice40] DIR
//
// DIR holds timings_up5k.txt and timings_hx1k.txt (share/icebox of an
// installed icestorm). The output, delays.txt, names both files with
// their SHA-256; delays.sha256 is the hash of the output, which the
// tests of the package check. Each delay is the largest of the slow
// corner over both edges and all bits of a bus, in picoseconds.
package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

var devices = []string{"up5k", "hx1k"}

// wanted lists the cells of the database to keep.
var wanted = []string{
	"CEMux", "ICE_CARRY_IN_MUX", "InMux", "IO_PAD", "LocalMux",
	"LogicCell40", "Odrv4", "PRE_IO", "SB_MAC16_MAC_U_16X16_BYPASS",
	"SB_MAC16_MUL_S_16X16_BYPASS", "SB_MAC16_MUL_U_16X16_BYPASS",
	"SB_RAM40_4K", "SRMux", "Span4Mux_v4",
}

func main() {
	out := flag.String("o", "internal/techmap/ice40", "output directory")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: icetiming [-o dir] DIR")
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *out); err != nil {
		fmt.Fprintln(os.Stderr, "icetiming:", err)
		os.Exit(1)
	}
}

func run(in, out string) error {
	var texts [][]byte
	for _, d := range devices {
		b, err := os.ReadFile(filepath.Join(in, "timings_"+d+".txt"))
		if err != nil {
			return err
		}
		texts = append(texts, b)
	}
	data, err := table(texts)
	if err != nil {
		return err
	}
	sum := fmt.Sprintf("%x  delays.txt\n", sha256.Sum256(data))
	for _, f := range []struct {
		name string
		data []byte
	}{{"delays.txt", data}, {"delays.sha256", []byte(sum)}} {
		err := os.WriteFile(filepath.Join(out, f.name), f.data, 0o644)
		if err != nil {
			return err
		}
	}
	return nil
}

var index = regexp.MustCompile(`\[\d+\]`)

// table returns delays.txt for the timing files of the devices.
func table(texts [][]byte) ([]byte, error) {
	var b bytes.Buffer
	b.WriteString("# Written by tools/icetiming from the timing files of " +
		"Project IceStorm\n# (ISC license). Do not edit.\n" +
		"# device cell what from to picoseconds\n")
	for i, d := range devices {
		fmt.Fprintf(&b, "# timings_%s.txt %x\n", d, sha256.Sum256(texts[i]))
	}
	for i, d := range devices {
		rows, err := parse(texts[i])
		if err != nil {
			return nil, fmt.Errorf("timings_%s.txt: %w", d, err)
		}
		var keys []string
		for k := range rows {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			fmt.Fprintf(&b, "%s %s %d\n", d, k, rows[k])
		}
	}
	return b.Bytes(), nil
}

// parse returns the largest delay of every path and setup time of the
// wanted cells.
func parse(text []byte) (map[string]int, error) {
	rows, cell := map[string]int{}, ""
	for n, line := range strings.Split(string(text), "\n") {
		f := strings.Fields(line)
		if len(f) == 2 && f[0] == "CELL" {
			cell = f[1]
			continue
		}
		if len(f) < 4 || !slices.Contains(wanted, cell) ||
			f[0] != "IOPATH" && f[0] != "SETUP" {
			continue
		}
		from := index.ReplaceAllString(f[1], "")
		to := index.ReplaceAllString(f[2], "")
		if f[0] == "SETUP" {
			// The edge of the data does not matter, the larger counts.
			_, from, _ = strings.Cut(from, ":")
		}
		if from == "" {
			return nil, fmt.Errorf("line %d: no pin", n+1)
		}
		for _, t := range f[3:] {
			p := strings.Split(t, ":")
			v, err := strconv.ParseFloat(p[len(p)-1], 64)
			if err != nil || len(p) != 3 {
				return nil, fmt.Errorf("line %d: bad delay %q", n+1, t)
			}
			k := strings.Join([]string{
				cell, strings.ToLower(f[0]), from, to,
			}, " ")
			rows[k] = max(rows[k], int(v+0.5))
		}
	}
	if len(rows) == 0 {
		return nil, errors.New("no delays")
	}
	return rows, nil
}

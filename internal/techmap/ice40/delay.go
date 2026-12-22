package ice40

import (
	_ "embed"
	"strconv"
	"strings"
	"sync"
)

//go:embed delays.txt
var delaysText string

var delayTable = sync.OnceValue(func() map[string]int {
	m := map[string]int{}
	for line := range strings.Lines(delaysText) {
		if strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimSpace(line)
		if i := strings.LastIndexByte(line, ' '); i > 0 {
			m[line[:i]], _ = strconv.Atoi(line[i+1:])
		}
	}
	return m
})

// Delay returns the time in picoseconds from one pin of a cell of the
// device database to another, for the device "up5k" or "hx1k", at the
// slow corner. The names are those of delays.txt.
func Delay(device, cell, from, to string) (ps int, ok bool) {
	ps, ok = delayTable()[strings.Join(
		[]string{device, cell, "iopath", from, to}, " ")]
	return ps, ok
}

// Setup returns how long before the edge at the pin clock the data at
// pin must be stable, in picoseconds.
func Setup(device, cell, pin, clock string) (ps int, ok bool) {
	ps, ok = delayTable()[strings.Join(
		[]string{device, cell, "setup", pin, clock}, " ")]
	return ps, ok
}

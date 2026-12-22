package icebox

import (
	"fmt"
	"slices"
)

// Text decodes the characters on the serial output port: out are the
// rows of Result.Out (or the wanted ones of v), and a bit takes clocks
// rows. A character is a start bit, eight bits from the lowest on and a
// stop bit; one with a bit that is neither 0 nor 1 or without its stop
// bit is an error, and one that the last row cuts off is left out.
func (v *Vectors) Text(out []string, port string, clocks int) (string,
	error,
) {
	k := slices.Index(v.Out, port)
	if k < 0 || clocks < 1 {
		return "", fmt.Errorf("no output %s", port)
	}
	at := func(i int) byte { return out[i][k] }
	var text []byte
	for i := 1; i < len(out); i++ {
		if at(i) != '0' || at(i-1) != '1' {
			continue
		}
		start := i
		mid := func(n int) int { return start + n*clocks + clocks/2 }
		if mid(9) >= len(out) {
			break
		}
		c := byte(0)
		for n := range 10 {
			b := at(mid(n))
			switch {
			case b != '0' && b != '1', n == 0 && b != '0',
				n == 9 && b != '1':
				return string(text), fmt.Errorf("row %d: bit %d of a "+
					"character is %c", mid(n), n, b)
			case n > 0 && n < 9:
				c |= (b - '0') << (n - 1)
			}
		}
		text = append(text, c)
		i = mid(9)
	}
	return string(text), nil
}

// Wanted is the outputs of v as Text takes them.
func (v *Vectors) Wanted() []string {
	out := make([]string, len(v.Rows))
	for i, r := range v.Rows {
		out[i] = r.Out
	}
	return out
}

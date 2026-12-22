package impl

import (
	"fmt"
	"regexp"
	"strings"
)

// Family is an FPGA family the open flow builds for (#80).
type Family string

// The first-class families.
const (
	ICE40 Family = "ice40"
	ECP5  Family = "ecp5"
	Gowin Family = "gowin"
)

// Part is the target device as the tools name it. The part database
// (#83) can build one directly; ParsePart covers the command line until
// it is connected.
type Part struct {
	// Name is the canonical part name, as recorded.
	Name   string `json:"name"`
	Family Family `json:"family"`
	// Device is nextpnr's device: "up5k", "25k" or, for Gowin, the full
	// part number. Package and Speed are nextpnr's too; Gowin has them
	// in Device.
	Device  string `json:"device"`
	Package string `json:"package,omitempty"`
	Speed   string `json:"speed,omitempty"`
	// Chip is the Gowin chip database ("GW1N-9C"): the die revision that
	// is marked on the chip and is not part of the part number.
	Chip string `json:"chip,omitempty"`
}

var (
	ice40Part = regexp.MustCompile(`^(?:ice40-?)?` +
		`(lp384|lp1k|lp4k|lp8k|hx1k|hx4k|hx8k|up3k|up5k|u4k)` +
		`-([a-z0-9]+(?::4k)?)$`)
	ecp5Part = regexp.MustCompile(`^lfe5(u|um|um5g)-(12|25|45|85)f` +
		`-([678])(bg256|bg381|bg554|bg756|mg285|tg144)([ci]?)$`)
	gowinPart = regexp.MustCompile(`^(gw[125][a-z]*)-(?:lv|uv|ux|ev)` +
		`([0-9]{1,3})(c?)[a-z]{2}[0-9]+[a-z]*(?:c[0-9]/i[0-9]|es)$`)
	gowinChip = regexp.MustCompile(`^GW[0-9][A-Z]*-[0-9]+[A-Z]?$`)
)

// ecp5Packages maps the package of an ECP5 part number to nextpnr's.
var ecp5Packages = map[string]string{
	"bg256": "CABGA256", "bg381": "CABGA381", "bg554": "CABGA554",
	"bg756": "CABGA756", "mg285": "CSFBGA285", "tg144": "TQFP144",
}

// ParsePart reads a part name in any letter case: "ice40-up5k-sg48" (or
// "up5k-sg48"), "LFE5U-25F-6BG256C" or "GW1NR-LV9QN88PC6/I5". chip, for
// Gowin only, names the chip database when the part number alone does
// not ("GW1N-9C"). Whether the package exists is the tool's answer, not
// this function's.
func ParsePart(name, chip string) (Part, error) {
	low := strings.ToLower(strings.TrimSpace(name))
	up := strings.ToUpper(low)
	chip = strings.ToUpper(strings.TrimSpace(chip))
	if m := gowinPart.FindStringSubmatch(low); m != nil {
		if chip != "" && !gowinChip.MatchString(chip) {
			return Part{}, fmt.Errorf("%q is not a Gowin chip name such "+
				"as GW1N-9C", chip)
		}
		return Part{Name: up, Family: Gowin, Device: up,
			Chip: chip}, nil
	}
	if chip != "" {
		return Part{}, fmt.Errorf("a chip name applies to Gowin parts "+
			"only, not to %q", name)
	}
	if m := ice40Part.FindStringSubmatch(low); m != nil {
		return Part{Name: "ice40-" + m[1] + "-" + m[2], Family: ICE40,
			Device: m[1], Package: m[2]}, nil
	}
	if m := ecp5Part.FindStringSubmatch(low); m != nil {
		dev := m[2] + "k"
		if m[1] != "u" {
			dev = m[1] + "-" + dev
		}
		return Part{Name: up, Family: ECP5, Device: dev,
			Package: ecp5Packages[m[4]], Speed: m[3]}, nil
	}
	return Part{}, fmt.Errorf("%q is not an iCE40, ECP5 or Gowin part "+
		"name such as ice40-up5k-sg48, LFE5U-25F-6BG256C or "+
		"GW1NR-LV9QN88PC6/I5", name)
}

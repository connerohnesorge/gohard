package impl

import (
	"fmt"
	"strings"

	"github.com/connerohnesorge/gohard/v2/internal/parts"
)

// Part is the target device in the record, as the tools name it. The
// part database (internal/parts, #83) says what a part number means;
// describe writes its answer in this form.
type Part struct {
	// Name is the canonical part name: "ice40-up5k-sg48",
	// "LFE5U-25F-6BG256C" or "GW1NR-LV9QN88PC6/I5".
	Name string `json:"name"`
	// Family is "ice40", "ecp5" or "gowin".
	Family string `json:"family"`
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

func familyName(f parts.Family) string {
	return strings.ToLower(f.String())
}

// Describe is p as the record has it.
func Describe(p parts.Part) Part {
	out := Part{Name: strings.ToUpper(p.Name),
		Family: familyName(p.Family)}
	switch p.Family {
	case parts.Gowin:
		out.Device, out.Chip = out.Name, p.Device
	case parts.ICE40:
		out.Name = "ice40-" + p.Device + "-" + p.Package
		out.Device, out.Package = p.Device, p.Package
	case parts.ECP5:
		out.Device = strings.TrimPrefix(p.NextpnrArgs()[0], "--")
		out.Package, out.Speed = p.Package, p.Speed
	}
	return out
}

// ParsePart resolves a part named on the command line, in any spelling
// of parts.Resolve. chip, for Gowin only, names the die when the part
// number alone does not ("GW1N-9C"). Unlike parts.Resolve it refuses a
// part of another family and a chip that the part is not made with.
func ParsePart(name, chip string) (parts.Part, error) {
	p, err := parts.Resolve(name, chip)
	if err != nil {
		return parts.Part{}, err
	}
	if err := Buildable(p); err != nil {
		return parts.Part{}, err
	}
	if chip = strings.TrimSpace(chip); chip != "" {
		if p.Family != parts.Gowin {
			return parts.Part{}, fmt.Errorf("a chip name applies to "+
				"Gowin parts only, not to %q", name)
		}
		if parts.GowinDie(chip) != p.Device {
			return parts.Part{}, fmt.Errorf("%s is made with the chip "+
				"%s, not %q", p.Name, p.Device, chip)
		}
	}
	return p, nil
}

// Buildable reports whether the open flow builds for p, as an error.
func Buildable(p parts.Part) error {
	if _, ok := families[p.Family]; ok {
		return nil
	}
	return fmt.Errorf("%q is not an iCE40, ECP5 or Gowin part name such "+
		"as ice40-up5k-sg48, LFE5U-25F-6BG256C or GW1NR-LV9QN88PC6/I5",
		p.Name)
}

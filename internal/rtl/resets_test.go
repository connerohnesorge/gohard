package rtl_test

import (
	"testing"

	"github.com/connerohnesorge/gohard/v2/internal/rtl"
)

func TestNamesReset(t *testing.T) {
	for name, want := range map[string]bool{
		"rst": true, "RST_N": true, "nrst": true, "sysrst": true,
		"arstn": true, "presetn": true, "Reset": true, "u1.i_rst": true,
		"burst_rst": true, "wb_rst": true,
		"first": false, "is_first_i": false, "burst": false,
		"BurstLen": false, "worst": false, "clear": false, "": false,
	} {
		if got := rtl.NamesReset(name); got != want {
			t.Errorf("%q: %v", name, got)
		}
	}
}

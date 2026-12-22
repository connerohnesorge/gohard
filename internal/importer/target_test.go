package importer

import (
	"strings"
	"testing"
)

func TestTarget(t *testing.T) {
	const (
		dev = "set_global_assignment -name DEVICE 5CSEMA5F31C6\n"
		top = "set_global_assignment -name TOP_LEVEL_ENTITY top\n"
		sdc = "set_global_assignment -name SDC_FILE sub\\\\t.sdc\n"
		pin = "set_location_assignment PIN_AF14 -to clk\n"
	)
	xpr := func(part, top string) string {
		return `<Project><Configuration><Option Name="Part" Val="` +
			part + `"/></Configuration><FileSets>` +
			`<FileSet Type="Constrs"><File Path="$PPRDIR/../a.xdc"/>` +
			`<File Path="$PSRCDIR/c/b.tcl"/></FileSet>` +
			`<FileSet Type="DesignSrcs"><Config>` +
			`<Option Name="TopModule" Val="` + top + `"/></Config>` +
			`</FileSet><FileSet Type="SimulationSrcs"><Config>` +
			`<Option Name="TopModule" Val="tb"/></Config></FileSet>` +
			`</FileSets></Project>`
	}
	for _, c := range []struct {
		name, src, want string
		hints           int
	}{
		{"d/counter.qsf", dev + top + sdc + pin, `targets:
  counter:
    top: top
    part: 5CSEMA5F31C6
    constraints:
      - counter.qsf
      - sub/t.sdc
`, 0},
		{"p.qsf", dev + top, `targets:
  p:
    top: top
    part: 5CSEMA5F31C6
`, 0},
		{"p.qsf", dev + sdc, "", 1},
		{"p.qsf", top + sdc + pin, "", 1},
		{"p.qsf", top + strings.Replace(dev, "5CSEMA5F31C6", "AUTO", 1),
			"", 0},
		{"p.qsf", dev + strings.Replace(top, " top\n", " \"a b\"\n", 1),
			"", 0},
		{"my proj.qsf", dev + top, `targets:
  imported:
    top: top
    part: 5CSEMA5F31C6
`, 0},
		{"proj/c.xpr", xpr("xc7a35tcpg236-1", "top"), `targets:
  c:
    top: top
    part: xc7a35tcpg236-1
    constraints:
      - ../a.xdc
`, 0},
		{"proj/c.xpr", xpr("", "top"), "", 0},
		{"proj/c.xpr", xpr("xc7a35tcpg236-1", "$x"), "", 0},
	} {
		p := ParseQSF(c.name, []byte(c.src))
		if strings.HasSuffix(c.name, ".xpr") {
			p = ParseXPR(c.name, []byte(c.src))
		}
		got := ""
		if p.Target != nil {
			_, got, _ = strings.Cut(string(Render(c.name,
				Config{Target: p.Target})), "\n")
		}
		if got != c.want || len(p.Diagnostics) != c.hints {
			t.Errorf("%s\n%s\ngot\n%s%v", c.name, c.src, got,
				p.Diagnostics)
		}
	}
}

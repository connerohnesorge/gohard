package importer

import "github.com/connerohnesorge/gohard/v2/internal/tcl"

// The Tcl files gohard import reads (ModelSim .do scripts, Quartus .qsf
// files and OSVVM .pro scripts) are split by internal/tcl. The .do and
// .qsf readers skip a command with a substitution with a hint; the .pro
// reader (pro.go) substitutes the variables of its fixed profile.
// Nothing is ever run.

type (
	word    = tcl.Word
	command = tcl.Command
)

// splitTcl splits src into commands.
func splitTcl(src []byte) ([]command, *tcl.SyntaxError) {
	return tcl.Split(src)
}

// splitTclRange splits src[from:to] into commands.
func splitTclRange(src []byte, from, to int) ([]command,
	*tcl.SyntaxError) {
	return tcl.SplitRange(src, from, to)
}

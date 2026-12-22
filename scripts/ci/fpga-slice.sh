#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The system of #107 again in GoHard's own simulator, which takes some
# minutes and which `go test` leaves out: the vectors must be those the
# recorded bitstream was compared with. No FPGA tool runs. Needs the
# submodule testdata/neorv32.
. "$(dirname "$0")/lib.sh"

[ -d testdata/neorv32/rtl/core ] ||
	die "testdata/neorv32 is not checked out"

group "vectors of the recorded system"
go test -count=1 -timeout 60m -run '^TestSlowVectors$' ./tools/oracle \
	-args -oracle.slow
endgroup
summary "- the system of #107: the simulator gives the recorded vectors"

#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# gohard impl --incremental on scripted edits (#89), in the shell with
# the FPGA tools (nix develop .#fpga). The bitstream of each incremental
# run must do what GoHard's simulator says, as that of a full run does,
# and must not change from run to run; nextpnr must finish however the
# build before was broken up. Times and fmax are reported only: they
# mean little on a shared machine. It takes an hour or two.
#
#   bash scripts/ci/impl-bench.sh
. "$(dirname "$0")/lib.sh"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
go build -o "$work/gohard" ./cmd/gohard
go build -o "$work/implbench" ./tools/implbench

bench() {
	group "implbench $*"
	"$work/implbench" -gohard "$work/gohard" -work "$work/builds" "$@" |
		tee "$work/out"
	endgroup
	summary "- implbench $*: $(tail -n 1 "$work/out")"
	rm -rf "$work/builds"
}

bench -stress 25
bench
bench -ecp5

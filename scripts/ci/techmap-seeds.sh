#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The technology mapper (#99) against the designs it maps, at many more
# random designs, memories, multipliers and NEORV32 programs than a pull
# request has. Pull requests: MORE=1 (the plain `go test` default), with
# every named design; nightly: MORE=16.
. "$(dirname "$0")/lib.sh"

MORE=${MORE:-16}
case "$MORE" in
'' | 0 | *[!0-9]*) die "MORE must be a positive number, got '$MORE'" ;;
esac

group "technology mapping, $MORE times the random designs"
go test -count=1 -timeout 60m \
	-run '^(TestSingle|TestRandom|TestMemories|TestMultipliers|TestNEORV32)$' \
	./internal/techmap -args -techmap.more="$MORE"
endgroup
summary "- technology mapping at $MORE times the designs: no mismatch"

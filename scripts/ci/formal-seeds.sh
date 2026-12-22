#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The proof engines against the simulator on many random designs (#96):
# every counterexample and cover trace is repeated by the simulator in
# the step the engines say. Pull requests: 60 designs (the plain
# `go test` default); nightly: DESIGNS=2000. A failure names its design;
# commit it under testdata/seeds/gen.
. "$(dirname "$0")/lib.sh"

DESIGNS=${DESIGNS:-2000}
case "$DESIGNS" in
'' | *[!0-9]*) die "DESIGNS must be a number, got '$DESIGNS'" ;;
esac

group "proofs of $DESIGNS random designs"
go test -count=1 -timeout 60m -run '^TestRunsReplay$' \
	./internal/formal/prove -args -prove.designs="$DESIGNS"
endgroup
# With and without the hardware that synthesis infers (#77).
go test -count=1 -timeout 60m -run '^TestInferred$' \
	./internal/formal/prove -args -prove.infer="$((DESIGNS / 10))"
summary "- proofs of $DESIGNS random designs: the simulator agrees"

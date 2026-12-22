#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The proof engines against the simulator on many random designs (#96):
# every counterexample and cover trace is repeated by the simulator in
# the step the engines say. Pull requests: 60 designs (the plain
# `go test` default); nightly: DESIGNS=2000. A failure names its design;
# commit it under testdata/seeds/gen. Then the verdicts on SMALL odd
# designs (many clocks, resets, latches, assumptions) against all states
# they reach, and BENCHES of them against long simulations. Last, what
# proofs take for a reset in RESETS designs, against a judge that knows
# only docs/formal.md; START moves on to designs that no run had yet.
. "$(dirname "$0")/lib.sh"

DESIGNS=${DESIGNS:-2000}
case "$DESIGNS" in
'' | *[!0-9]*) die "DESIGNS must be a number, got '$DESIGNS'" ;;
esac

SMALL=${SMALL:-3000}
BENCHES=${BENCHES:-3000}
RESETS=${RESETS:-10000}
START=${START:-0}
case "$SMALL$BENCHES$RESETS$START" in
*[!0-9]*) die "SMALL, BENCHES, RESETS and START must be numbers" ;;
esac

group "proofs of $DESIGNS random designs"
go test -count=1 -timeout 60m -run '^TestRunsReplay$' \
	./internal/formal/prove -args -prove.designs="$DESIGNS"
# With and without the hardware that synthesis infers (#77).
go test -count=1 -timeout 60m -run '^TestInferred$' \
	./internal/formal/prove -args -prove.infer="$((DESIGNS / 10))"
endgroup
summary "- proofs of $DESIGNS random designs: the simulator agrees"

group "verdicts on $SMALL small designs and $BENCHES testbenches"
go test -count=1 -timeout 60m -run '^(TestSound|TestBenches)$' \
	./internal/formal/prove -args -prove.sound="$SMALL" \
	-prove.benches="$BENCHES"
endgroup
summary "- verdicts on $SMALL small designs: every state agrees"
summary "- proofs in $BENCHES testbenches: no simulation breaks one"

group "resets of $RESETS designs from $START"
go test -count=1 -timeout 60m -run '^TestResetJudge$' \
	./internal/formal/check -args -check.resets="$RESETS" \
	-check.resetsfrom="$START"
endgroup
summary "- resets of $RESETS designs: no proof leaves out a run it must cover"

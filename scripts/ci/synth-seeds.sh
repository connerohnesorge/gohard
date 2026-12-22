#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Synthesis against the simulator at many seeds (#75): the corpus of
# testdata/synth, random processes and random NEORV32 programs. Pull
# requests: SEEDS=2 (the plain `go test` default), with every design;
# nightly: SEEDS=16.
. "$(dirname "$0")/lib.sh"

SEEDS=${SEEDS:-16}
case "$SEEDS" in
'' | *[!0-9]*) die "SEEDS must be a number, got '$SEEDS'" ;;
esac

group "synthesis agreement at $SEEDS seeds"
go test -count=1 -timeout 60m \
	-run '^(TestCorpus|TestRandom|TestNEORV32CPU)$' ./internal/synth \
	-args -synth.seeds="$SEEDS"
endgroup
summary "- synthesis at $SEEDS seeds: agrees with the simulator"

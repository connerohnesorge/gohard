#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Random synthesizable VHDL through the simulator, the RTL IR, the
# technology mapper, the exports and, if TOOLS names them, Yosys and GHDL
# (#94). Nightly: N=2000 designs that no night before had, without tools.
# In the nix shell .#fpga: TOOLS=yosys,ghdl. A failure leaves a small
# design in testdata/seeds/synth, to be committed with the fix.
. "$(dirname "$0")/lib.sh"

N=${N:-2000}
TOOLS=${TOOLS:-none}
FROM=${FROM:-$((${GITHUB_RUN_NUMBER:-0} * 10000))}
for v in "$N" "$FROM"; do
	case "$v" in
	'' | *[!0-9]*) die "N and FROM must be numbers, got '$v'" ;;
	esac
done

group "synthfuzz, $N designs from seed $FROM, tools: $TOOLS"
out=$(mktemp)
status=0
go run ./tools/synthfuzz -from "$FROM" -n "$N" -tools "$TOOLS" \
	${LOG:+-log "$LOG"} | tee "$out" || status=$?
endgroup
summary "- $(tail -n 1 "$out")"
rm -f "$out"
exit "$status"

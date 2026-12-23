#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# detlint over the whole module (#30): banned world access, goroutines,
# select and map order reaching output, outside internal/env/realenv
# and cmd/.
#
# In CI it runs lint.sh too, so that every system lints the files that
# are built on it, and the workflow needs no step of its own for it.
. "$(dirname "$0")/lib.sh"

[ -d tools/detlint ] ||
	die "tools/detlint is missing; the detlint gate cannot run"
group "go run ./tools/detlint ./..."
fail=0
go run ./tools/detlint ./... || fail=1
endgroup

if in_actions; then
	bash scripts/ci/lint.sh || fail=1
fi
exit "$fail"

#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# Fails when go.mod or go.sum is not what go mod tidy writes (#49). It
# may download modules that only tests of dependencies need, so it is a
# step of its own and not a gen-check hook.
. "$(dirname "$0")/lib.sh"

group "go mod tidy -diff"
go mod tidy -diff ||
	die "go.mod or go.sum is not tidy; run 'go mod tidy' and commit the result"
endgroup

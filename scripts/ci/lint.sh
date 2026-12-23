#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# golangci-lint with .golangci.yml over the whole module: about 80
# linters, and depguard's import rules between the packages.
#
# Usage: lint.sh [GOOS...]
#
# Each GOOS is linted in turn, because files with build constraints are
# only checked for the systems they build on; the default is this one.
#
# The golangci-lint on PATH is used when it is the pinned version (see
# lib.sh). Otherwise the pinned one is built from the module proxy, once
# per version, into the user's cache folder. Set GOLANGCI_LINT to use
# another binary.
. "$(dirname "$0")/lib.sh"

module=$(go list -m)
grep -q "$module/internal/" .golangci.yml ||
	die ".golangci.yml has no import rule for $module; when the module" \
		"path changes, change it in the depguard rules too"
stale=$(grep -Eo 'github\.com/connerohnesorge/gohard(/v[0-9]+)?/[a-z]+/' \
	.golangci.yml | grep -v "^$module/" | sort -u || true)
[ -z "$stale" ] ||
	die ".golangci.yml has import rules for another module path than" \
		"$module, which would never match: $stale"

version_of() { "$1" version --short 2>/dev/null || true; }

pinned() {
	local on_path cache
	if [ -n "${GOLANGCI_LINT:-}" ]; then
		printf '%s\n' "$GOLANGCI_LINT"
		return
	fi
	on_path=$(command -v golangci-lint || true)
	if [ -n "$on_path" ] &&
		[ "v$(version_of "$on_path")" = "$GOLANGCI_LINT_VERSION" ]; then
		printf '%s\n' "$on_path"
		return
	fi
	cache=${XDG_CACHE_HOME:-$HOME/.cache}/gohard-lint
	cache=$cache/$GOLANGCI_LINT_VERSION-$(go env GOVERSION)
	if [ ! -x "$cache/golangci-lint$(go env GOEXE)" ]; then
		notice "building golangci-lint $GOLANGCI_LINT_VERSION" >&2
		GOBIN=$cache go install \
			"$GOLANGCI_LINT_MODULE@$GOLANGCI_LINT_VERSION" >&2 || return 1
	fi
	printf '%s\n' "$cache/golangci-lint$(go env GOEXE)"
}

lint=$(pinned) || die "cannot build golangci-lint $GOLANGCI_LINT_VERSION"

[ "$#" -gt 0 ] || set -- "$(go env GOOS)"
fail=0
for os in "$@"; do
	group "golangci-lint run (GOOS=$os)"
	# Another run, in an editor or another checkout, is no failure.
	GOOS=$os "$lint" run --allow-parallel-runners ./... || fail=1
	endgroup
done
[ "$fail" -eq 0 ] || die "golangci-lint reports the findings above"

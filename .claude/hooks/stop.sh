#!/usr/bin/env bash
# Claude Code's Stop hook: Claude may not end its turn while the linters
# or the tests fail. It runs scripts/ci/lint.sh, scripts/ci/detlint.sh
# and the whole of `go test ./...`, in that order, and blocks the stop at
# the first that fails, with the end of its output as the reason.
#
# What needs no run: files that passed before (commits do not matter,
# only contents), and a checkout with nothing of its own, that is a
# commit of origin/main without changes, which CI has tested.
#
# A block is JSON on stdout, not exit code 2, because Claude Code takes
# exit code 2 for a missing hook, and lets Claude stop, when stderr
# holds "No such file", as the output of a failing test may.
#
# It never waits forever and never passes in silence:
#   - A hook that reaches the timeout in settings.json is cancelled and
#     blocks nothing. This one stops its checks before that and blocks;
#     go keeps the results of the packages that passed.
#   - A missing tool blocks, with what to install.
#   - After $max_blocks blocks in one turn without a change to any file
#     Claude may stop, and the user is told that the checks still fail.
#
# Works with bash 3.2 (macOS), GNU bash (Linux) and Git Bash (Windows).
set -uo pipefail

limit=${GOHARD_STOP_LIMIT:-1700} # seconds, below settings.json's timeout
max_blocks=3
input=$(cat)

# field NAME prints a string or boolean field of the hook's input.
field() {
	printf '%s' "$input" | tr '\n' ' ' |
		sed -nE 's/.*"'"$1"'"[[:space:]]*:[[:space:]]*"?([^",}]*).*/\1/p'
}

# json prints stdin as a JSON string.
json() {
	printf '"'
	LC_ALL=C tr -d '\000-\010\013-\037' |
		LC_ALL=C sed -e 's/\\/\\\\/g' -e 's/"/\\"/g' \
			-e "s/$(printf '\t')/\\\\t/g" |
		LC_ALL=C awk 'NR > 1 { printf "\\n" } { printf "%s", $0 }'
	printf '"'
}

# The checkout Claude works in: a worktree of this repository, or else
# the one that this hook is in.
root=$(cd "$(dirname "$0")/../.." && pwd)
common() { git -C "$1" rev-parse --path-format=absolute --git-common-dir; }
cwd=$(field cwd)
if [ -n "$cwd" ] && top=$(git -C "$cwd" rev-parse --show-toplevel 2>&1) &&
	[ "$(common "$top" 2>&1)" = "$(common "$root" 2>&1)" ] &&
	[ -f "$top/scripts/ci/lint.sh" ]; then
	root=$top
fi
cd "$root" || exit 1

tmp=$(mktemp -d)
job=
clean_up() {
	if [ -n "$job" ]; then
		kill -TERM -- "-$job" 2>/dev/null
		sleep 1
		kill -KILL -- "-$job" 2>/dev/null
	fi
	rm -rf "$tmp"
}
trap clean_up EXIT
trap 'exit 1' HUP INT TERM

state=$(common .)/gohard-stop
mkdir -p "$state"

# tree prints the hash of every file git would commit now. The objects
# it needs go to $tmp, not to the repository.
tree() {
	local index objects
	index=$(git rev-parse --git-path index)
	objects=$(cd "$(git rev-parse --git-path objects)" && pwd)
	[ ! -f "$index" ] || cp "$index" "$tmp/index"
	mkdir -p "$tmp/objects"
	export GIT_INDEX_FILE=$tmp/index GIT_OBJECT_DIRECTORY=$tmp/objects
	export GIT_ALTERNATE_OBJECT_DIRECTORIES=$objects
	git add -A >/dev/null 2>&1 && git write-tree
}
files=$(tree) || files=

session=$(field session_id | tr -cd 'A-Za-z0-9_-')
blocks=$state/blocks-${session:-none}
count=0
if [ "$(field stop_hook_active)" = true ] && [ -f "$blocks" ]; then
	read -r last count <"$blocks" || true
	[ "$last" = "$files" ] || count=0
fi

# block TEXT keeps Claude from stopping, with stdin as the output.
block() {
	count=$((count + 1))
	echo "${files:-unknown} $count" >"$blocks"
	if [ "$count" -gt "$max_blocks" ]; then
		rm -f "$blocks"
		printf '{"systemMessage": %s}\n' "$(printf '%s\n%s' \
			"NOT VERIFIED: Claude stops, but $1" \
			"The stop hook blocked $max_blocks times and no file changed." |
			json)"
		exit 0
	fi
	{
		printf '%s\n\n' "$1"
		tail -c 6000
	} >"$tmp/reason"
	printf '{"decision": "block", "reason": %s}\n' \
		"$(json <"$tmp/reason")"
	exit 0
}

pass() {
	rm -f "$blocks"
	exit 0
}

command -v go >/dev/null ||
	block "the linters and the tests cannot run: go is not on PATH." <<-EOF
		Tell the user to start Claude Code where go is, for example in
		\`nix develop\`. Do not work around this hook.
	EOF

[ -n "$files" ] ||
	block "the linters and the tests did not run: git cannot read the files." \
		<<<"$(git status 2>&1 | tail -n 20)"

if [ "$files" = "$(git rev-parse -q --verify 'HEAD^{tree}')" ] &&
	git merge-base --is-ancestor HEAD origin/main 2>/dev/null; then
	pass
fi
passed="$files $(go env GOVERSION GOOS GOARCH | tr '\n' ' ')"
grep -qxF "$passed" "$state/passed" 2>/dev/null && pass

# run NAME COMMAND... runs a check in its own process group, so that all
# of it can be stopped at the limit.
log=$state/last.log
run() {
	local name=$1 status=0
	shift
	set -m
	"$@" >"$log" 2>&1 </dev/null &
	job=$!
	set +m
	while kill -0 "$job" 2>/dev/null; do
		if [ "$SECONDS" -ge "$limit" ]; then
			block "$name did not finish within $limit seconds, so nothing says that it passes." <<-EOF
				What passed is cached, so another try gets further. Try to
				stop again, or run it yourself and look at what hangs:
				$*
			EOF
		fi
		sleep 0.2
	done
	wait "$job" || status=$?
	job=
	return "$status"
}

run "golangci-lint" bash scripts/ci/lint.sh ||
	block "golangci-lint fails (bash scripts/ci/lint.sh). Fix each finding; the tests have not run yet." <"$log"
run "detlint" bash scripts/ci/detlint.sh ||
	block "detlint fails (bash scripts/ci/detlint.sh). Fix each finding; the tests have not run yet." <"$log"
if ! run "go test" go test -timeout 25m ./...; then
	# The output is long: leave out the packages that passed.
	grep -vE '^(ok  |\?   |PASS$)' "$log" >"$tmp/fails"
	block "the tests fail (go test ./...; all of the output is in $log). Fix the code, not the tests, unless a test is wrong." <"$tmp/fails"
fi

# The checks may not have changed the files, or this is not what passed.
rm -rf "$tmp/index" "$tmp/objects"
[ "$(tree)" = "$files" ] ||
	block "files changed while the checks ran, so they must run again." \
		<<<"$(git status --short | head -n 20)"
{
	echo "$passed"
	head -n 99 "$state/passed" 2>/dev/null
} >"$tmp/passed"
cp "$tmp/passed" "$state/passed"
pass

#!/usr/bin/env bash
# Tests stop.sh in a throwaway repository, with fakes for go and
# golangci-lint, in a few seconds. scripts/ci/selftest.sh runs it.
set -uo pipefail
here=$(cd "$(dirname "$0")" && pwd)
top=$(cd "$here/../.." && pwd)
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
fail=0

r=$tmp/repo
mkdir -p "$r/.claude/hooks" "$r/scripts/ci" "$tmp/bin"
cp "$here/stop.sh" "$r/.claude/hooks/"
cp "$top/scripts/ci/"{lib,lint,detlint}.sh "$r/scripts/ci/"
cp "$top/.golangci.yml" "$top/go.mod" "$r/"
mkdir -p "$r/tools/detlint"
echo 'package main' >"$r/tools/detlint/main.go"
git="git -C $r -c user.name=t -c user.email=t@invalid"
git init -q "$r"
$git add -A
$git commit -qm base

# Each fake appends its name to $tmp/ran and fails if $tmp/bad-NAME is
# there, with that file as its output.
cat >"$tmp/bin/go" <<'EOF'
#!/usr/bin/env bash
case "$1 ${2:-}" in
"list -m") sed -n 's/^module //p' go.mod; exit ;;
env*) echo go1 linux amd64; exit ;;
run*) name=detlint ;;
test*) name=test ;;
esac
echo "$name" >>"$FAKES/ran"
[ ! -f "$FAKES/slow-$name" ] || sleep 60
[ ! -f "$FAKES/bad-$name" ] || { cat "$FAKES/bad-$name"; exit 1; }
EOF
cat >"$tmp/bin/lint" <<'EOF'
#!/usr/bin/env bash
echo lint >>"$FAKES/ran"
[ ! -f "$FAKES/bad-lint" ] || { cat "$FAKES/bad-lint"; exit 1; }
EOF
chmod +x "$tmp/bin/"*

# stop ACTIVE runs the hook as Claude Code does, into $tmp/out.
stop() {
	: >"$tmp/ran"
	printf '{"session_id":"s1","cwd":"%s","stop_hook_active":%s,%s}' \
		"$r" "$1" '"last_assistant_message":"\"stop_hook_active\": x"' |
		FAKES=$tmp GOLANGCI_LINT=$tmp/bin/lint \
			PATH="${P:-$tmp/bin:$PATH}" GOHARD_STOP_LIMIT=${LIMIT:-60} \
			"$BASH" "$r/.claude/hooks/stop.sh" >"$tmp/out" 2>"$tmp/err"
	status=$?
}

# want NAME RAN TEXT checks which checks ran and the output: no TEXT
# means that Claude may stop in silence.
want() {
	local ran out ok=1
	ran=$(tr '\n' ' ' <"$tmp/ran")
	out=$(cat "$tmp/out")
	[ "$status" -eq 0 ] && [ "$ran" = "$2" ] || ok=0
	case "$out" in
	"$3"*) [ -n "$3" ] || [ -z "$out" ] || ok=0 ;;
	*) ok=0 ;;
	esac
	if [ "$ok" = 0 ]; then
		echo "FAIL $1: exit $status, ran '$ran', printed:" >&2
		cat "$tmp/out" "$tmp/err" >&2
		fail=1
	else
		echo "ok   stop hook: $1"
	fi
}
block='{"decision": "block", "reason": "'
all='lint detlint test '

stop false
want "a commit that main lacks is checked" "$all" ""
stop false
want "what passed is not checked again" "" ""
$git commit -q --allow-empty -m more
stop false
want "nor is a commit of the same files" "" ""

echo change >"$r/new.txt"
printf 'a.go:1:2: "bad"\tC:\\x\n' >"$tmp/bad-lint"
stop false
want "failing lint blocks" "lint " "${block}golangci-lint fails"
grep -qF 'a.go:1:2: \"bad\"\tC:\\x\n' "$tmp/out" ||
	{ echo "FAIL: the output is not quoted as JSON" >&2; fail=1; }
rm "$tmp/bad-lint"

echo "x.go: go" >"$tmp/bad-detlint"
stop true
want "failing detlint blocks" "lint detlint " "${block}detlint fails"
rm "$tmp/bad-detlint"

printf 'ok  \tgood\nopen x: No such file or directory\nFAIL\tp\n' \
	>"$tmp/bad-test"
stop true
want "a failing test blocks" "$all" "${block}the tests fail"
grep -qF 'open x: No such file' "$tmp/out" && ! grep -qF good "$tmp/out" ||
	{ echo "FAIL: want the failures and nothing else" >&2; fail=1; }
stop true
want "the fourth stop in a row without a change is let through" "$all" \
	'{"systemMessage": "NOT VERIFIED: Claude stops, but the tests fail'
stop false
want "a new turn starts at the first block" "$all" "${block}the tests fail"
stop true
stop true
echo changed >"$r/new.txt"
stop true
want "a change starts the count again" "$all" "${block}the tests fail"
rm "$tmp/bad-test"
stop true
want "a fix lets Claude stop" "$all" ""

echo slow >"$r/new.txt"
touch "$tmp/slow-test"
LIMIT=3 stop false
want "a hang blocks" "$all" \
	"${block}go test did not finish within 3 seconds"
rm "$tmp/slow-test"

mkdir "$tmp/nogo"
for t in bash cat tr sed awk git mktemp mkdir cp rm tail head sleep dirname; do
	ln -s "$(command -v "$t")" "$tmp/nogo/$t"
done
P=$tmp/nogo stop false
want "a missing go blocks" "" \
	"${block}the linters and the tests cannot run: go is not on PATH"

rm "$r/new.txt"
$git update-ref refs/remotes/origin/main HEAD
rm -rf "$r/.git/gohard-stop"
stop false
want "main without changes is not checked" "" ""
echo local >"$r/new.txt"
stop false
want "main with changes is" "$all" ""

exit "$fail"

#!/usr/bin/env bash
# shellcheck source-path=SCRIPTDIR
# The one list of nightly fuzz targets (#30). Each entry is
# "<FuzzTarget> <package> [root|local]". The third field says where a
# crash input is committed: "root" (default) is the repo-root
# testdata/fuzz/<Target>/ that the #30 targets replay themselves;
# "local" is <package>/testdata/fuzz/<Target>/, which Go replays
# automatically, for helper targets that do not read the root corpus.
#
# With GOHARD_FUZZ_SEEDED_CRASH=1 (nightly dispatch input seed_crash)
# the list also holds FuzzSeededCrash (tools/fuzzselftest), which fails
# on purpose so the crash pull request flow can be proven on demand.
#
# Usage: fuzz-targets.sh         one entry per line
#        fuzz-targets.sh --json  GitHub Actions matrix include list
. "$(dirname "$0")/lib.sh"

TARGETS=(
	"FuzzAIGER ./internal/formal/aig local"
	"FuzzAnalyze ./internal/sema local"
	"FuzzChipDB ./internal/parts local"
	"FuzzConfig ./internal/config root"
	"FuzzConstraint ./internal/constraint local"
	"FuzzDecode ./internal/xz local"
	"FuzzElab ./internal/elab local"
	"FuzzElaborate ./internal/synth local"
	"FuzzFormat ./internal/format root"
	"FuzzImplResults ./internal/impl local"
	"FuzzImport ./internal/importer local"
	"FuzzIndex ./internal/span local"
	"FuzzLSPReplay ./internal/server root"
	"FuzzMap ./internal/techmap local"
	"FuzzModelCheck ./internal/formal/mc local"
	"FuzzParse ./internal/parser root"
	"FuzzPreserve ./internal/rtl/infer local"
	"FuzzProof ./internal/formal/proof local"
	"FuzzRandom ./internal/synth local"
	"FuzzReadBLIF ./internal/rtl/export local"
	"FuzzReadJSON ./internal/rtl/export local"
	"FuzzReadRTLIL ./internal/rtl/export local"
	"FuzzReader ./internal/trace local"
	"FuzzResolve ./internal/parts local"
	"FuzzSAT ./internal/formal/sat local"
	"FuzzSim ./internal/simrun local"
	"FuzzSplit ./internal/tcl local"
	"FuzzStrip ./internal/synth local"
)
if [ "${GOHARD_FUZZ_SEEDED_CRASH:-}" = "1" ]; then
	TARGETS+=("FuzzSeededCrash ./tools/fuzzselftest root")
fi

if [ "${1:-}" = "--json" ]; then
	sep=""
	printf '['
	for e in "${TARGETS[@]}"; do
		# shellcheck disable=SC2086 # split the entry into fields
		set -- $e
		printf '%s{"target":"%s","package":"%s","corpus":"%s"}' \
			"$sep" "$1" "$2" "${3:-root}"
		sep=","
	done
	printf ']\n'
else
	printf '%s\n' "${TARGETS[@]}"
fi

# CI scripts

The GitHub Actions workflows (`.github/workflows/pr.yml`,
`.github/workflows/nightly.yml`) call only these scripts, so every gate
runs the same way locally:

```
nix develop -c bash scripts/ci/<script>.sh [args]
```

All scripts run under bash 3.2+ on Linux, macOS and Git Bash on Windows
(`shell: bash` in the workflows), work from any directory, and source
`lib.sh` for shared helpers. CI pins Go with `actions/setup-go`
`go-version: '1.27.x'` and `GOTOOLCHAIN=local`.

## Pull-request workflow (`pr.yml`)

Triggers: `pull_request`, pushes to `main` and `v1`, manual dispatch.

| #30 check | Where | Status |
| --- | --- | --- |
| `go build`, `go vet`, `go test ./...` on Linux, macOS, Windows | `build.sh` | wired |
| Fuzz-corpus replay of `testdata/fuzz/<Target>/` | `build.sh` (plain `go test`) | wired; each target reads the root corpus itself |
| `gofmt` and `golines -m 80` (golines pinned to v0.13.0 in `lib.sh`) | `format.sh` | wired |
| Generated-file sync (`go generate ./...` then compare) | `gen-check.sh` | wired; no generators exist yet |
| Kind renumbering | `gen-check.d/*.sh` hook | later: #31 adds `10-kind-numbers.sh` |
| Gates fail when they should: a hand-edited generated file and a renumbered kind fail `gen-check.sh`, the fuzz crash flow pushes its branch and opens (or links) the pull request, Claude Code's Stop hook blocks on failing lint and tests | `selftest.sh` (Linux; throwaway clone, fake `go`/`gh` for the fuzz flow) | wired |
| `golangci-lint` with every rule of `.golangci.yml`, including depguard's [import rules](../../docs/architecture.md#import-rules), on Linux, macOS and Windows | `lint.sh` (v2.14.0, pinned in `lib.sh` and built from the module proxy), which `detlint.sh` runs in CI; `lint.sh linux darwin windows` checks the files of all three anywhere | wired |
| `detlint` | `detlint.sh` (`go run ./tools/detlint ./...`) | wired; needs `tools/detlint` (#30) |
| `go test -race` on Linux | `race.sh` | wired for `internal/env/realenv`, `internal/jsonrpc2` and `internal/server` (real pipe transport), and `TestParallelJobs` and `TestCacheCorpus` of `internal/sema` (#52) |
| `go.mod` and `go.sum` tidy (`go mod tidy -diff`) | `tidy.sh` (Linux; may download modules, so it is not a gen-check hook) | wired (#49) |
| Parser-regression set (`pr` submodules, stdlib, corpus) | `regression.sh pr` | placeholder; later #31 with #8's `corpus.yaml` |
| Corpus designs at seeds 0..3, including the v1.1 designs `prot_cond`, `gc_heap`, `psl_comments`, the six #63 designs and the two #66 designs (`psl_named`, `psl_vunit`); the racy `race_order` must report `sim/race` at every seed after 0 (`races_by_design`) | `go test` (`internal/corpus` `TestCorpus`, `-corpus.seeds` defaults to 4); `SEEDS=4 corpus-seeds.sh` adds `-corpus.require-sim` and the oracle check | wired; designs that cannot simulate yet are logged by plain `go test` and fail under `corpus-seeds.sh` until the sequential interpreter registers `simrun.DefaultCode` |
| `testdata/cli` fixtures at `-p 1` and `-p 16` | `go test` (`internal/cli`) | wired |
| `testdata/lsp` and `testdata/parse` fixtures | `go test` | `testdata/lsp` wired (#25, see its README); `testdata/parse` later (#31) |
| Liveness workload (60 s virtual, 5 s no-progress rule) | `go test` | wired: `TestLiveness` and `TestNoProgressRule` in `internal/server` |
| Liveness with the analyzer of `gohard lsp` | `go test` | wired: `TestLSPLivenessRealAnalyzer` in `internal/cli` |
| Headless Neovim end-to-end test (Linux) | `nvim.sh` (job `editors`, `nix develop` provides Neovim) | wired (#38): `editors/nvim/test/run.sh`, including the nvim-lspconfig file of `editors/upstream` (#65) |
| Helix stdio connection test | `go test` (`TestHelixStdio` in `cmd/gohard`, real pipes) | wired (#38); command line from the upstream entry `editors/upstream/helix/gohard.diff` (#65) |
| Debug adapter stdio test and the debugger's corpus properties | `go test` (`TestDAPStdio` in `cmd/gohard`, real pipes; `TestReplayTrace` and `TestReverseStep` in `internal/simdbg`) | wired (#68): nvim-dap's requests on `wait_forms` and `assert_fail`; Neovim itself is not run |
| Zed stdio connection test | `go test` (`TestZedStdio` in `cmd/gohard`, real pipes; Zed itself is not run) | wired (#65): command line from `editors/zed/src/lib.rs` |
| VS Code extension: unit tests (settings, manifest, TextMate grammar), `vsce package`, end-to-end test in VS Code under `xvfb-run` on VS Code 1.91.1 and the current release (Linux) | `vscode.sh` (job `vscode`, `nix develop` provides Node and `xvfb-run`; `@vscode/test-electron` downloads VS Code); the VSIX is kept as the `gohard-vsix` artifact | wired (#3): `editors/vscode/test/run.sh`; `TestVSCodeManifest` in `cmd/gohard` checks the manifest against the server under plain `go test` |
| GHW exports read back by GHDL's `ghwdump` (Linux) | `ghwdump.sh` (job `ghwdump`, `nix develop` provides GHDL); plain `go test` skips the ghwdump part of `TestGhwdump` when `ghwdump` is not on PATH | wired (#60): every corpus golden, the sample, the shapes trace and random traces |
| Coverage files read by lcov's `genhtml` (Linux) | `genhtml.sh` (job `genhtml`, `nix develop` provides lcov); plain `go test` skips `TestGenhtml` when `genhtml` is not on PATH | wired (#62): every corpus coverage golden, the `check-sim-coverage` fixture and a test design, with branches, no warning allowed |
| `docs/libraries.md` examples | new step | later: #1 |

Formatting scope: every tracked or untracked, non-ignored `*.go` file,
except files under any `testdata/` directory (test inputs, analyzer
fixtures) and files whose header matches
`// Code generated ... DO NOT EDIT.` (those are covered by the sync
check instead). Override the golines binary with `GOLINES=golines`.

Generated-file sync: `gen-check.sh` snapshots content hashes of all
tracked and untracked files, runs `go generate ./...`, and fails naming
each changed or new file with its diff. In CI it also requires a clean
`git status`. Afterwards it runs every `gen-check.d/*.sh` hook (see
`gen-check.d/README.md`); later stages put checks there that
`go generate` cannot express, such as a renumbered kind.

Windows: the workflow sets `core.autocrlf false` before checkout so
fixtures and Go files keep LF bytes.

## Nightly workflow (`nightly.yml`)

Triggers: daily schedule and manual dispatch (inputs `fuzztime`,
default `10m`, and `seed_crash`, default false).

| #30 item | Where | Status |
| --- | --- | --- |
| Fuzz each target for 10 minutes | `fuzz-targets.sh` (the one list) and `fuzz.sh` (one matrix job per target) | wired for every target in `fuzz-targets.sh` |
| Crash opens a PR adding the minimized input under `testdata/fuzz/<Target>/` | `fuzz.sh` | wired, provable on demand with dispatch input `seed_crash` (see below); pushes `fuzz/<Target>-<id>`, prints the compare URL, then `gh pr create`. GitHub refuses the PR unless Settings > Actions > General > Workflow permissions > "Allow GitHub Actions to create and approve pull requests" is on, or the `FUZZ_PR_TOKEN` secret holds a token with contents and pull-requests write; otherwise the job fails naming that setting and the compare URL. `selftest.sh` covers both paths |
| Every corpus design at 64 seeds | `corpus-seeds.sh` (`SEEDS=64`, the default): `TestCorpus` (including the `races_by_design` check of `race_order`, #63: `sim/race` at seeds 1..63, at least two traces) and `TestNativeBodiesCorpus` (native ieee bodies against interpreted ones, #59) with `-corpus.seeds=64 -corpus.require-sim`, then `go run ./tools/oracle trace tree golden` | wired; fails while the sequential interpreter is missing |
| Synthesis against the simulator at 16 seeds | `synth-seeds.sh` (`SEEDS=16`, the default): `TestCorpus`, `TestRandom` and `TestNEORV32CPU` of `internal/synth`; pull requests run every design at `-synth.seeds` 2 | script ready (#75); needs a step in `nightly.yml` |
| The system of #107 in the simulator again, against the vectors its bitstream was compared with | `fpga-slice.sh` (`TestSlowVectors` of `tools/oracle`, about 3 minutes); pull requests compare the hashes of the sources and of the mapped netlist | script ready (#107); needs a step in `nightly.yml` |
| Technology mapping at 16 times the random designs | `techmap-seeds.sh` (`MORE=16`, the default): `internal/techmap` with `-techmap.more`; pull requests run every named design at 1 | script only, not in `nightly.yml` yet (#99) |
| Proofs of random designs against the simulator | `formal-seeds.sh` (`DESIGNS=2000`, `SMALL=3000`, `BENCHES=3000`, the defaults): `TestRunsReplay`, `TestSound` and `TestBenches` of `internal/formal/prove`; pull requests run 60, 80 and 40; `TestInferred` on a tenth of `DESIGNS`, pull requests 16 | not wired: `.github/workflows` needs a nightly step (#96) |
| Random synthesizable designs | `synthfuzz.sh` (`N=2000` new seeds each night; `TOOLS=yosys,ghdl` in the nix shell `.#fpga`): `tools/synthfuzz`; pull requests run 40 designs and every seed of `testdata/seeds/synth` | script only, not in `nightly.yml` yet (#94) |
| Full parser-regression list (`pr` and `nightly` submodules) | `regression.sh nightly` | placeholder; later #31 |
| Incremental place and route on scripted edits | `impl-bench.sh`: `tools/implbench` in `nix develop .#fpga` | script only, not in `nightly.yml` yet (#89) |
| Replay every LSP session in `testdata/seeds/` | `lsp-seeds.sh` | wired (`TestSeeds`, `TestLSPReplaySeeds`) |
| Benchmarks (#19, #22, #59), recorded, never failing | `bench.sh` | wired; runs every `Benchmark*` that exists (simulation throughput: `BenchmarkSim` and `BenchmarkSimNEORV32`, with `simfs/s` and NEORV32 `cycles/s`) and the #19 latency benchmark (`tools/bench`), uploads `bench.txt` |

Crash pull requests: `fuzz.sh` moves the input Go wrote to
`<pkg>/testdata/fuzz/<Target>/<id>` to the repo-root
`testdata/fuzz/<Target>/<id>` (or keeps it in the package for entries
marked `local`), pushes branch `fuzz/<Target>-<id16>`, opens the PR with
`gh` and fails the job. An existing branch of the same name is not
reopened. The job has `contents: write` and `pull-requests: write`. A PR
opened with the default `GITHUB_TOKEN` does not trigger the `pr`
workflow, so set the secret `FUZZ_PR_TOKEN` (fine-grained, contents and
pull-requests write) for the PR to show its red checks. Local dry run:
`FUZZ_OPEN_PR=0 bash scripts/ci/fuzz.sh FuzzIndex ./internal/span local 30s`.

Seeded crash (proving the flow on demand): dispatch `nightly` with
`seed_crash` true (`gh workflow run nightly.yml --ref v1 -f
seed_crash=true -f fuzztime=1m`). The `targets` and `fuzz` jobs then
set `GOHARD_FUZZ_SEEDED_CRASH=1`, so `fuzz-targets.sh` adds one entry,
`FuzzSeededCrash ./tools/fuzzselftest root`, and that matrix job runs
the same `fuzz.sh` path as the real targets: its `cras` seed passes,
the fuzzer finds an input starting with `crash` in under a second, Go
minimizes it, and `fuzz.sh` commits `testdata/fuzz/FuzzSeededCrash/<id>`
on `fuzz/FuzzSeededCrash-<id16>` and opens the pull request. Close that
pull request without merging and delete its branch; the minimized input
is always `crash`, so a later seeded run with the branch still present
only notes that the pull request is already open. The target skips
unless `GOHARD_FUZZ_SEEDED_CRASH=1`, so plain `go test ./...` (and the
crash pull request's own checks) pass, and scheduled runs never list
it. No corpus is ever saved under `testdata/fuzz/FuzzSeededCrash`.
Local dry run:
`GOHARD_FUZZ_SEEDED_CRASH=1 FUZZ_OPEN_PR=0 bash scripts/ci/fuzz.sh FuzzSeededCrash ./tools/fuzzselftest root 1m`
(then delete `testdata/fuzz/FuzzSeededCrash`).

## Release workflow (`release.yml`)

Triggers: `v*` tags. It first installs goreleaser and runs
`release-repro.sh`, which clones HEAD twice and runs `goreleaser
release --snapshot --clean` in each clone. The second clone is made
after the first build, under umask 077, with every file's mtime set to
2000-01-01. The script fails unless both builds write the same archive
names and byte-identical archives and `checksums.txt` (#50), and runs
`archive-check.sh` on both dists. `archive-check.sh` lists every archive
and fails if one lacks the binary, `internal/stdlib/LICENSE` or
`internal/stdlib/AUTHORS.md` (the IEEE-P1076 license the binary embeds,
#40), or the root `LICENSE` (MPL-2.0) and `AUTHORS.md` (#38), or if an entry lacks the file info `.goreleaser.yaml` pins:
owner `root:root` with uid and gid 0 (tar only), mode 0755 for the
binary and 0644 for the rest, and the commit time as mtime. It also
fails unless the Homebrew cask (`dist/homebrew/Casks/gohard.rb`) and
the Scoop manifest (`dist/scoop/gohard.json`) exist, are byte-identical
across the two clones, name only hashes from `checksums.txt` (four and
two), and the cask removes the macOS quarantine attribute (#69). Only
then does it run the real `goreleaser release --clean`, which publishes
the release and pushes the cask to `connerohnesorge/homebrew-tap` and
the manifest to `connerohnesorge/scoop-bucket` with the
`PACKAGES_GITHUB_TOKEN` secret (a token with contents write on both
repos; without it goreleaser skips both pushes). Last, `actions/attest`
signs build provenance for every archive and `checksums.txt`, which
needs the `id-token: write` and `attestations: write` permissions;
`docs/install.md` shows how to verify it. That step runs even when
goreleaser exits non-zero, as long as `dist/checksums.txt` exists:
goreleaser publishes the release before the cask and manifest pushes
and reports a failed push only at the end, so a release would
otherwise stay public without attestations. Local check (the second form
builds from the committed HEAD, not the working tree):

```
nix run nixpkgs#goreleaser -- release --snapshot --clean
bash scripts/ci/archive-check.sh
GORELEASER=$(nix build nixpkgs#goreleaser --no-link --print-out-paths)/bin/goreleaser \
  nix develop -c bash scripts/ci/release-repro.sh
```

The `vscode` job of `release.yml` (#3) runs after `goreleaser` once
goreleaser wrote `dist/checksums.txt` (the attest step's condition),
also when goreleaser failed after that. A release that already exists
for the tag, such as one created in the GitHub UI, does not count: when
goreleaser stopped before building the archives, nothing is published.
The job checks that `editors/vscode/package.json` carries the tag's
version (the `goreleaser` job checks it too, next to `flake.nix`),
builds the VSIX with `vsce package`, attaches `gohard-<version>.vsix`
to the release with `gh release upload`, then publishes it to the VS
Code Marketplace with the `VSCE_PAT` secret (an Azure DevOps token of
the publisher `connerohnesorge`) and to Open VSX with the `OVSX_PAT`
secret (a token of the namespace `connerohnesorge`). A store whose
secret is not set is skipped. `TestReleaseVSCodeAfterGoreleaser` in
`internal/cli` pins the job's guard.
A release bumps the version in `flake.nix`,
`editors/vscode/package.json` and `editors/vscode/package-lock.json`
(`npm version --no-git-tag-version X.Y.Z` in `editors/vscode`);
`TestVSCodeManifest` fails while the three differ.

## Rules (#30)

* CI downloads nothing beyond checking out submodules and the Go module
  cache (the pinned golines comes from the module proxy).
  The exceptions are the `editors` job, which installs Nix and
  takes Neovim from the flake's dev shell (#38), the `vscode` job,
  which takes Node and `xvfb-run` from it, installs the npm packages
  pinned by `editors/vscode/package-lock.json` and downloads VS Code
  (#3), the `ghwdump`
  job, which takes GHDL's `ghwdump` from the same dev shell to read
  the GHW exports (#60), and the `genhtml` job, which takes lcov's
  `genhtml` from it to read the coverage files (#62). GHDL and NVC never simulate or analyze in
  CI; hashes recorded by `tools/oracle` are compared.
* A missing submodule must fail with a message naming
  `git submodule update --init`; nothing is skipped. `TestImportPoC`
  (`internal/cli`) also needs the OSVVM submodules nested in
  `testdata/poc`: `git submodule update --init --recursive
  testdata/poc`.
* Release gate: a green `pr` run on all three OSes and a green `nightly`
  run on the same commit. Making `pr` required for merging is a branch
  protection setting on GitHub, not a file here.

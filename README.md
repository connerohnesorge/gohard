# GoHard

![GoHard mascot: two gophers under a GO HARD banner](docs/assets/gohard-banner.jpg)

GoHard is a VHDL language server, checker, formatter and simulator in
one pure-Go binary. Runs are deterministic: the same inputs and seed
give the same bytes on every OS.

## Demo

Neovim running this build of `gohard lsp` on the files in
[docs/demo](docs/demo). Regenerate the pictures with
`nix run .#demo-screenshots`.

![Hover on the signal added](docs/images/hover.png)

Hover on `added` shows the signal, its range, and the comment above its declaration.

![Completion of the prefix pic](docs/images/completion.png)

Completing `pic` offers the function `pick` and its signature.

![Go to definition of work.adder](docs/images/definition.png)

Go to definition on `work.adder` opens entity `adder`.

![References of the signal added](docs/images/references.png)

References for `added` lists the declaration and both uses.

![Signature help for the call pick](docs/images/signature.png)

Signature help in `pick(` names the parameters, highlights the active
one, and says `pick` is declared in `architecture rtl of alu`.

![Document symbols of entity alu](docs/images/symbols.png)

The outline lists entity `alu` as Interface, its ports and signal
`added` as Variable, process `tick` as Method and instance `u_add` as
Object.

![Lint warnings and an undeclared name in one file](docs/images/diagnostics.png)

Lint warnings and an undeclared name in the same file, with signs and virtual text.

## Install

Pick one:

* Homebrew (macOS, Linux):
  `brew install --cask connerohnesorge/tap/gohard`
* Scoop (Windows):
  `scoop bucket add connerohnesorge https://github.com/connerohnesorge/scoop-bucket`,
  then `scoop install connerohnesorge/gohard`
* nixpkgs: `nix profile install nixpkgs#gohard` (nixpkgs can lag a
  release behind)
* The Nix flake: `nix profile install github:connerohnesorge/gohard`,
  or `nix run github:connerohnesorge/gohard -- version`.
* Go 1.27 or newer:
  `go install github.com/connerohnesorge/gohard/v3/cmd/gohard@latest`
* A release binary from
  [GitHub Releases](https://github.com/connerohnesorge/gohard/releases)
  for linux, darwin or windows on amd64 or arm64. Verify the archive
  with `sha256sum -c checksums.txt --ignore-missing`, and where it
  came from with `gh attestation verify <archive> --repo
  connerohnesorge/gohard`.

[docs/install.md](docs/install.md) has the details of each path and
of verifying a release.

Then run `gohard version`. It prints the version, the commit, the
bundled IEEE library tag and commit, and the Go toolchain:

```
version 2.0.0
commit <40-hex commit>
ieee 1076-2019 16a012320947d378611cc7457f64ed76cb52bac4
go go1.27.2
```

## Use

* `gohard check` checks a project; `gohard fmt` formats it, and
  `gohard fmt -` formats standard input to standard output (exit 1 if it
  does not parse; with `--check`, exit 1 if it would change).
* `gohard check` also runs the lint rules `lint/unused-signal`,
  `lint/sensitivity-list` and `lint/latch` as warnings, which fail a
  run only under `--strict`; `lint/clock-edge-style` is off. The
  `lint.*` keys in [docs/config.md](docs/config.md) set each rule to
  `off`, `hint` or `warning`.
* `gohard check --format junit` writes JUnit XML for CI test reports,
  next to `text`, `json` and `sarif` ([docs/ci.md](docs/ci.md)).
* `gohard check --sim` also runs testbenches; a failure prints the
  `gohard check --repro FILE` command that replays it. `gohard check --coverage` also writes their statement,
  branch and PSL cover coverage as lcov files under `.gohard/coverage/`
  (`genhtml` reads them); `gohard coverage merge` sums several runs.
* `gohard check --synth` also checks that the design is synthesizable:
  every design top, or `--top NAME` with `--generic NAME=VALUE`.
  `gohard synth --top NAME -o FILE` writes the netlist of one top
  ([docs/rtl-ir.md](docs/rtl-ir.md) is the format), and with `--format
  report` lists its registers, memories, state machines and multipliers
  ([docs/inference.md](docs/inference.md)). The `synth/`
  diagnostics follow [docs/synth-subset.md](docs/synth-subset.md).
  The language server reports them on save and shows the registers,
  memories and state machines in hovers and lenses
  ([docs/editors.md](docs/editors.md#synthesis)).
* `gohard check --formal` proves or refutes the assertions and PSL cover
  directives of a design without a testbench: see
  [docs/formal.md](docs/formal.md). With `--synth` it also decides what
  synthesis found: [docs/synth-checks.md](docs/synth-checks.md).
* `gohard trace export --format vcd|fst|ghw TRACE` converts a run's
  trace from `.gohard/traces/` for a waveform viewer.
* `gohard impl --part NAME` builds a bitstream for iCE40, ECP5 or Gowin
  with GHDL, Yosys and nextpnr, which you install yourself
  ([docs/impl.md](docs/impl.md)).
* `gohard trace diff A B` finds where two runs differ, and `gohard check
  --sim --replay TRACE` drives a design from a recorded trace
  ([docs/traces.md](docs/traces.md)).
* `gohard lsp` is the language server over stdio. It shows signals in
  Surfer and values in the editor ([docs/editors.md](docs/editors.md#waveforms-in-surfer)).
* `gohard dap` debugs a testbench over the Debug Adapter Protocol
  (Neovim through nvim-dap, VS Code): step forward and back by
  statement, process, delta or time, stop on signal events and
  conditions, ask which process drove a value, open finished traces
  and fork a run with a signal forced
  ([docs/editors.md](docs/editors.md#debugging)).
* `gohard import FILE` writes `gohard.yaml` from a ModelSim `.do`,
  Vivado `.xpr`, Quartus `.qsf`, FuseSoC `.core` or OSVVM `.pro` file
  ([docs/libraries.md](docs/libraries.md)).

## VHDL support

| Standard | Analysis | Simulation |
| --- | --- | --- |
| VHDL-1993, 2000, 2002, 2008 | yes, with PSL in VHDL and PSL verification units (`vunit`, `vmode`, `vprop`) | yes |
| VHDL-2019 (`standard: "2019"`) | yes: conditional analysis, 64-bit `INTEGER`, conditional `return ... when`, inferred constraints, generic maps on subprogram calls, composite `'IMAGE` | yes |
| VHDL-2019 protected types | generics (on the variable, `is new`, in the header), arrays, records and pointers of protected types, nested protected types, `private` variables, method aliases, protected function parameters, shared-variable ports | yes, with `'PATH_NAME`/`'INSTANCE_NAME` of protected objects |
| VHDL-2019 `std.env` and `std.reflection` | yes | dates and times from `simulation.env.epoch`, `GETENV` from `simulation.env.vars` or `--env`, `DIR_*`, the VHDL and PSL assert APIs, `std.reflection`; `--real-env` reads the real clock and environment |

Garbage collection reclaims unreachable access-type objects. Design
writes land in `.gohard/run/<hash>/`. A legal construct GoHard does not
implement yet is reported as `unsupported/construct` ("... is not
supported yet, please report", exit 2).

Editor setup (Neovim plugin, Helix snippet, Zed and VS Code
extensions) is in [docs/editors.md](docs/editors.md). Config keys are
in [docs/config.md](docs/config.md).

## Build from source

```sh
nix develop -c go build ./cmd/gohard
nix develop -c go test -p 4 ./...
```

Releases are built by goreleaser on `v*` tags
(`.goreleaser.yaml`, `.github/workflows/release.yml`). Try it locally
with `nix run nixpkgs#goreleaser -- release --snapshot --clean`.
The archives are reproducible: two clones of the same commit give
byte-identical archives and `checksums.txt`, which the release job
checks with `scripts/ci/release-repro.sh` before it publishes. The
same run pushes the Homebrew cask and the Scoop manifest and attests
the archives (`actions/attest`).

## License

GoHard is licensed under the [Mozilla Public License 2.0](LICENSE).
Contributions use a DCO sign-off; see [CONTRIBUTING.md](CONTRIBUTING.md).
The bundled IEEE packages in `internal/stdlib` are Apache-2.0.

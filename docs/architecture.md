# GoHard v1 architecture

GoHard is a pure-Go 1.27 VHDL language server with a built-in pure-Go
simulator: one binary, `gohard`, module
`github.com/connerohnesorge/gohard/v3`. This file is the package contract.
The GitHub issues are the source of truth and win where they differ
(#4 holds the principles and settled decisions, #23 tracks v1.0). Every
package follows [philosophy.md](philosophy.md) (P1-P8).

## Data flow

```
bytes ─ lexer ─ tokens+trivia ─ (conditional analysis) ─ parser ─ CST
  CST ─ ast (typed views) ─ sema/resolve ─ elab ─ sim kernel ─ trace
                   │                                        │
                 ide (LSP features)           exports: VCD, FST, GHW
```

* Bytes come only through `env.FS`. Every stage below is a pure function
  of its inputs: the same bytes, config, standard, defines and seed give
  byte-identical diagnostics, trees, traces and LSP messages (P1).
* The server and the simulator are state machines:
  `Step(State, Event) -> (State, []Effect)` (P3). Requests, edits, timer
  fires, file results and simulation slices are events; sending, reading
  and scheduling are effects done by a thin shell. Queue order is time,
  then priority, then sequence number. Snapshots are immutable values with
  counter-based IDs; a result for an older snapshot is never published.
* Parallel work is limited to pure jobs (for example parsing the files of
  a snapshot, `-p N`) run through `env.Jobs`; results are stored per index
  and merged in canonical order, so `-p 1` and `-p 16` give identical
  bytes. If jobs panic, every runner re-raises the panic of the lowest
  panicking index (what `env.Sequential` raises), so a crash and its crash
  file never depend on `-p` or scheduling.
* There is one project-root rule, `config.FindRoot` (probing with
  `Lstat`, so a dangling `gohard.yaml` link is `config/unreadable`, exit
  2), and one config loader, `config.Load` plus `config.ApplyDefines`
  (via `cli.Invocation.LoadConfig`); every command and the server use
  them.
* A diagnostic with a path always has a position: file-level
  diagnostics sit at `1:1`, so text is always `file:line:col`.
* Every unbounded computation runs under a step, delta or simulated-time
  budget, never wall time (P7).

## Packages

Lower layers never import higher ones. `cmd/gohard` only builds the real
Env, maps SIGINT/SIGTERM to 130/143, and calls `cli.Run`.

| Layer | Package | Responsibility | Owner |
| --- | --- | --- | --- |
| 0 | `internal/env` | the `Env` value and its door interfaces; pure helpers (`Shuffle`, `SplitMix64`, `Map`) | #29 |
| 0 | `internal/env/realenv` | the OS doors; with `cmd/` the only code that touches the world | #29 |
| 0 | `internal/env/simenv` | seeded simulated doors with fault injection (P6) | #29 |
| 0 | `internal/span` | file IDs, byte spans, line index, UTF-8/16/32 positions | #20 |
| 0 | `internal/diag` | the diagnostic table, `Diagnostic`, sorting, exit codes, text/JSON/SARIF/JUnit renderers; `diag/junittest` checks JUnit XML against the committed `junit-10.xsd` | #20, #61 |
| 1 | `internal/config` | `gohard.yaml` via `yaml.Node`; project root; the key table that generates the schema and `docs/config.md` | #28 |
| 1 | `internal/text` | immutable document text and incremental edits | #25 |
| 1 | `internal/gen/vhdlgen` | seeded generator of small, legal, bounded VHDL designs (entities, generics, processes, waits, resolved signals) for `FuzzElab`, `FuzzSim` and property tests; a pure function of (seed, bytes) | #58 |
| 1 | `internal/token` | token kinds; per-standard keyword table (data); PSL flags | #31 |
| 1 | `internal/xz` | a bounded pure-Go xz decoder, for Apicula's chip databases | #83 |
| 1 | `internal/tcl` | Tcl split into commands and words, never evaluated | #81 |
| 1 | `internal/parts` | part numbers to nextpnr options, package pins and boards, from hashed committed data (`tools/genparts`) or an installed Apicula database | #83 |
| 2 | `internal/constraint` | PCF, LPF, CST, SDC, QSF, XDC and PDC files in one lossless model, and the checks against ports and pins; see [constraints](constraints.md) | #81, #82 |
| 2 | `internal/lexer` | bytes + standard -> tokens with trivia; PSL modes; conditional analysis as a token pass | #31 |
| 2 | `internal/cst` | lossless red/green tree, content-derived IDs, kinds generated from `kinds.yaml` | #31 |
| 3 | `internal/parser` | hand-written error-tolerant recursive descent; `rules.csv` standard gates | #31 |
| 3 | `internal/ast` | typed wrappers over the CST | #31 |
| 4 | `internal/format` | the formatter (#32 rules), whole file and range | #32 |
| 4 | `internal/stdlib` | vendored IEEE-P1076 `1076-2019` `std`/`ieee`, per-standard views, integrity hashes, prebuilt | #33 |
| 4 | `internal/workspace` | file discovery, library mapping, snapshots | #34 |
| 4 | `internal/importer` | `gohard import`: pure readers of ModelSim `.do`, Vivado `.xpr`, Quartus `.qsf`, FuseSoC `.core` and OSVVM `.pro` files (a Tcl word splitter that evaluates nothing, `encoding/xml`, `yaml.Node`; `.pro` if conditions over a fixed variable profile, under a command budget) giving each listed VHDL file with its library and standard, and the planner and writer of the resulting `gohard.yaml`; the other files a project file names (included scripts, `depend:` cores) come through the `importer.Files` interface; new formats add a row to `importer.Formats` | #2, #64 |
| 5 | `internal/sema` | scopes, names, types, overloads, static evaluation (shared evaluator) | #34 |
| 4 | `internal/ieeenative` | native Go bodies of the hottest `std_logic_1164` and `numeric_std` functions, which sema's evaluator runs in simulation instead of the vendored source (see [native-bodies.md](native-bodies.md)) | #59 |
| 4 | `internal/libs` | `gohard libs detect`: the read-only search of vendor installs (Vivado, Quartus, Diamond, Radiant, Libero, Gowin EDA), vendor variables, `PATH` and GHDL library indexes through `env.FS`/`Getenv`; the `gohard.yaml` edits shared with the "library not found" quick fix | #1 |
| 5 | `internal/resolve` | queries over sema results: definition, references, hover data | #34 |
| 6 | `internal/target` | the `targets` of `gohard.yaml` loaded and bound to the top entity, for `gohard check`, `gohard impl` and the server | #82 |
| 5 | `internal/lint` | lint rules over a sema result, run by `gohard check` and the language server after `hier`; each unit's lint runs under a budget of 1,000,000 steps, past which the unit gets `sema/eval-limit` in place of its findings; `lint/clock-edge-style` looks at every unit, so when a unit over budget leaves it undecided, each other unit with a `'event` edge test gets `sema/eval-limit` for that rule | #54 |
| 5 | `internal/cache` | the on-disk analysis cache `.gohard/cache` (#37): whole-cache key, file format and versioning, recovery; sema stores and restores the entries (`sema.Cache`) | #37 |
| 6 | `internal/elab` | lowers a resolved design to a compact model; instance paths like `tb.dut.u0` | #35 |
| 6 | `internal/rtl` | the RTL IR of the synthesis and formal tools: types, builder, validator, canonical text, flattening, topological order and loops, Yosys `src` conversion; the std_ulogic table and the agreement law. Specs: [rtl-ir.md](rtl-ir.md), [semantics.md](semantics.md) | #72, #78 |
| 6 | `internal/rtl/cycle` | the cycle-level evaluator of the IR over 0, 1, x and z: registers, resets, latches, memories, several clocks | #72, #78 |
| 6 | `internal/rtl/rtltest` | for tests: random valid designs, `Refines` to compare two, and `Replay` of a simulator trace on the IR under the agreement law | #72, #78 |
| 6 | `internal/rtl/infer` | passes that find registers, memories, state machines, multipliers, counters and shift registers in the IR, and the inference report; see [inference.md](inference.md) | #77, #97 |
| 6 | `internal/rtl/gates` | memories to registers and operators to single-bit gates, IR to IR | #92 |
| 6 | `internal/rtl/export` | RTLIL, Yosys JSON and BLIF: writers, readers, name table, `CheckJSON` and `CheckBLIF`, and the `SBY` and `EQY` equivalence harnesses. See [export.md](export.md) | #92, #94 |
| 6 | `internal/techmap` | the RTL IR to iCE40 primitives (and-inverter graph with carries, rewriting, cut covering, memories, multipliers, pads) and a timing estimate; `techmap/ice40` has the primitives, their models and delays (`tools/icetiming`), `techmap/ice40/icetest` compares the models with a recording. See [techmap.md](techmap.md) | #99 |
| 6 | `internal/rtl/nettrace` | runs the RTL IR or a mapped netlist with the inputs of a recorded simulation and writes a `netlist-sim` trace | #75 |
| 6 | `internal/synth` | lowers an analyzed design to the RTL IR; see [Synthesis](#synthesis-75) | #75, #77 |
| 6 | `internal/synth/synthtest` | for tests: random synthesizable designs, a testbench for any of them, the comparison of simulator, IR, mapper and exports, and a minimiser; `tools/synthfuzz` adds Yosys and GHDL | #94 |
| 6 | `internal/sim` | single-threaded discrete-event kernel ordered by (time, delta, process sequence); a port shares the nets of its actual unless their values can differ (see [Sources and initial values](#sources-and-initial-values)), and `Model.Ranges` holds the checks of the values that one side of a port map may have and the other may not (`internal/elab/portrange.go` makes them: type conversions and `lenient: true`), except a port that its formal converts, `f(p) => n`, which a process connects | #35 |
| 6 | `internal/trace` | lossless native trace, a `Writer` fed by the kernel (`Recorder` in memory, `FileWriter` in chunks), a chunk-by-chunk `Reader`, canonical text form and storage (`doc.go`), value lookup; exports in `trace/vcd`, `trace/fst` and `trace/ghw` (pure Go, fixed bytes); `trace/waveform` is "Open waveform" | #36, #60, #73 |
| 6 | `internal/trace/tracemap` | map files, which relate the signals of two traces or of a trace and a design, and the conversion of values between their types | #76, #100 |
| 6 | `internal/trace/diff` | `gohard trace diff`: a pure, streaming comparison of two traces (`diff.Run`), its text and JSON reports, and the combined trace of both | #76 |
| 6 | `internal/replay` | drives a model from a recorded trace (`replay.Source`): one process with overrides (`sim.Override`) of the inputs and cut points; `simrun.Options.Replay` runs it | #100 |
| 6 | `internal/coverage` | the coverage of a simulation run: the coverable statements of the design's units, the collector the run installs as its `sema.StmtHook`, lcov encode, parse and merge | #62 |
| 6 | `internal/repro` | repro files and session headers (`"schema":1`) | #29 |
| 1 | `internal/formal/aig` | and-inverter graphs with latches and properties, their simulation, and AIGER 1.9 files; see [formal-engine.md](formal-engine.md) | #85, #93 |
| 1 | `internal/formal/sat` | the deterministic, budgeted, incremental CDCL solver of the formal engine | #85 |
| 2 | `internal/formal/proof` | proof certificates and the checker that validates them without trusting the engine or the solver; imports `aig` and `sat` | #85 |
| 3 | `internal/formal/mc` | the model checker: BMC, k-induction and IC3/PDR as a portfolio of pure jobs | #85 |
| 6 | `internal/formal/ts` | word-level transition systems and their translation to bits | #85 |
| 6 | `internal/formal/model` | what an RTL design means to a proof under [semantics.md](semantics.md): time, resets, unknown values, memories | #85, #78 |
| 6 | `internal/formal/export` | writes a model as AIGER, BTOR2 or SMT-LIB 2 | #93 |
| 8 | `internal/formal/check` | what `check --formal` and the editor report of a design, and the files that are kept; the committed certificates and witnesses are its test | #85, #96 |
| 7 | `internal/formal/prove` | decides the properties of a design, and repeats the runs that violate or cover them in the simulator; see [formal.md](formal.md) | #85, #96 |
| 6 | `internal/impl` | `gohard impl`: the open FPGA flow (nextpnr and the packers) through `env.Executor` behind the `impl.Frontend` interface (GoHard's own netlist for some iCE40 parts, GHDL and Yosys, RTLIL or an already mapped netlist), and the implementation record; `impl/replay` records and replays the tool runs for tests, `impl/reports` makes a record from the reports of Quartus or Gowin EDA (#90), `incremental.go` keeps places and wires of the build before (#89); see [impl.md](impl.md) | #84 |
| 7 | `internal/simdbg` | the simulation debugger: breakpoints, data breakpoints, stepping forward and back by replay from `simrun.Checkpoint`s, causes, forks and finished traces; see [Debugger](#debugger-68-74) | #68, #74 |
| 7 | `internal/dap` | the Debug Adapter Protocol state machine of `gohard dap` over a `simdbg.Session` or `simdbg.Post`, and its console commands | #68, #74 |
| 7 | `internal/ide` | LSP features as pure functions of a snapshot | #25 |
| 7 | `internal/jsonrpc2` | hand-rolled JSON-RPC 2.0 framing; the only goroutines (stdio reader and writer) | #25 |
| 7 | `internal/wcp` | a client of Surfer's waveform control protocol as a value: messages in, messages and results out, no I/O; `wcptest` has a simulated Surfer and plays recorded sessions | #76 |
| 7 | `internal/protocol` | LSP 3.17 types generated from `metaModel.json` | #25 |
| 8 | `internal/server` | the LSP event-loop state machine | #25 |
| 8 | `internal/cli` | command dispatcher and commands, taking an `env.Env` | #20, #26 |

In S1, `workspace.Discover` walks the project root and the command-line
paths only. Folders listed under `libraries:` in `gohard.yaml` are checked
for existence (`library/folder-missing`) but not yet searched; a library
folder outside the root (`../ext`) is added to discovery by library
mapping (#34), which must also count those files before `check` reports
`cli/no-files`.

`elab`, `sim`, `trace` and `repro` are not in #4's package list; they are
the homes for #35, #36 and #29. Tools live under `tools/`: `tools/detlint`
(#30) and the developer-only `tools/oracle` (#8, #88),
`tools/constraintoracle` (#82), `tools/formalbench` (#85), `tools/implbench` (#89) and `tools/icesim` (#94, #107: does an
iCE40 bitstream do what the simulator says), plus generators.

### Import rules

`.golangci.yml` states which package may import which, and depguard
checks it on every pull request (`scripts/ci/lint.sh`). The layers there
are coarser than the numbers above, and follow the direction in which the
packages really depend on each other. A package may import its own layer
and the ones below it:

| Rule | Packages |
| --- | --- |
| 5, front ends | `cli`, `corpus`, `dap`, `ide`, `server` |
| 4, engines | `coverage`, `elab`, `elab/psl`, `formal/check`, `formal/export`, `formal/model`, `formal/prove`, `formal/ts`, `impl`, `replay`, `resolve`, `sim`, `simdbg`, `simrun`, `synth`, `techmap` |
| 3, analysis and data models | `elab/hier`, `lint`, `rtl`, `sema`, `target`, `trace` |
| 2, syntax and project files | `cache`, `condanal`, `constraint`, `format`, `importer`, `lexer`, `parser`, `stdlib`, `workspace` |
| 1, basics | every other package, so also a new one until it is given a layer |

Some boundaries are inside a layer or cross them all:

* Only the standard library, `go.yaml.in/yaml/v3` and, in `tools/` and
  tests, `golang.org/x/tools` are imported from outside.
* `internal/` never imports `cmd/` or `tools/`.
* `net`, `os/exec`, `os/signal`, `syscall`, `unsafe`, `math/rand`, `log`
  and `internal/env/realenv` itself stay out of `internal/`, except in
  `internal/env/realenv` ([the env doors](#the-env-doors-29)). detlint
  checks the functions of the packages that are allowed, such as `os` and
  `time`.
* `internal/env/simenv`, `corpus`, `gen` and the test helpers are for
  tests and `tools/`. `internal/server/session.go` is the exception: a
  recorded session replays on the simulated doors.
* `server` reaches the analysis only through `server.Analyzer`, which
  `ide` implements and `cli` hands over. `dap` and `ide` do not import
  each other.
* `rtl` and `trace` know no VHDL: no `cst`, `parser`, `sema`, `eval` or
  `elab`.
* `sim` runs a `sim.Model` and knows nothing of what made it.
* `formal/aig`, `formal/proof` and `formal/sat`, which check a proof, do
  not import the engine that found it.

These rules are for code that ships; tests may import what they need,
except new modules. To add a package to layers 2 to 5, add it to the
`files` and the `deny` list of its layer.

## The env doors (#29)

`env.Env` fields: `Clock` (now, sleep, timers), `Rand`, `FS` (read, write,
temp+rename, remove, mkdir, stat/lstat, readlink, sorted readdir, streams
for textio), `Transport` (stdin, stdout, stderr), `Executor` (lookpath,
run, start; for `libs detect` and the waveform viewer), `Net`
(connections to loopback addresses only, with no name lookup; for the
waveform control protocol of Surfer, #76), `Getenv`, `Jobs` (the job
runner) and `Order` (in-delta process order). The seed is a `uint64`; seed
0 is declaration order and any other seed shuffles in-delta order as a
pure function of (seed, delta step).

`detlint` (a `go/analysis` analyzer, #30) reports in every package except
`internal/env/realenv` and `cmd/`: `time.Now`, `time.Sleep`, timers,
`math/rand`, `os.Getenv`, direct `os` file access, `net`, `os/exec`, `go`
and `select` statements, and map iteration whose order reaches output.
The one other exemption is `internal/jsonrpc2` (that package only, its
tests included), which may use `go` and `select` and nothing else
banned: its stdio reader and writer are the only goroutines in the core
(#4 P8, #25). `realenv` runs one more for each `Net` connection. The
single-threaded server waits for input, timers and cancellation through
`jsonrpc2.Conn.Next`, so it needs no `select`.

## Diagnostics (#20)

`internal/diag/table.go` is the only definition of codes, default
severities (error, warning, hint), exit classes and message templates;
wording is locked when v1.0 ships. Codes are `area/kebab-name`:

| Area | Owner | Examples |
| --- | --- | --- |
| `cli/` | #20 | `cli/usage`, `cli/not-implemented`, `cli/missing-path`, `cli/no-files` |
| `config/` | #28 | `config/unknown-key`, `config/redundant-default`, `config/builtin-define` |
| `workspace/` | #20, #31 | `workspace/file-too-large`, `workspace/symlink-loop` |
| `syntax/` | #31 | `syntax/error`, `syntax/standard`, `syntax/undefined-condition` |
| `library/` | #34 | `library/unmapped`, `library/duplicate-unit`, `library/import-cycle` |
| `stdlib/` | #33 | `stdlib/integrity` |
| `sema/` | #34 | `sema/ambiguous-overload`, `sema/eval-limit`, `sema/unchecked-unit` |
| `lint/` | #54 | `lint/unused-signal`, `lint/sensitivity-list`, `lint/latch`, `lint/clock-edge-style` |
| `unsupported/` | #20 | `unsupported/construct` ("please report") |
| `format/` | #32 | `format/would-change` |
| `sim/` | #35, #29 | `sim/budget-exceeded`, `sim/assert-error`, `sim/race` |
| `synth/` | #75, #77, #97, #99, #103 | `synth/unsupported`, `synth/latch`, `synth/comb-loop`, `synth/multi-driver`, `synth/sensitivity-list`, `synth/range-check`, `synth/delay-ignored`, `synth/budget-exceeded`, and the hints `synth/truncation`, `synth/initial-value`, `synth/unreachable-state`, `synth/dead-end-state`, `synth/bad-encoding` and `synth/reset-mismatch`; with `--map` also `synth/init-ignored`, `synth/memory-as-logic` |
| `formal/` | #85, #93, #96 | `formal/refuted`, `formal/unknown`, `formal/cover-unreachable`, `formal/unsupported`, `formal/internal`, `formal/replay-mismatch`, and the hints `formal/vacuous` and, in the editor, `formal/proved` |
| `import/` | #2, #64 | `import/ignored`, `import/missing-file`, `import/standard`, `import/unresolved-dependency` |
| `constraint/` | #82, #83 | `constraint/unknown-port`, `constraint/duplicate-pin`, `constraint/unconstrained-port`, `constraint/unknown-part` |
| `coverage/` | #62 | `coverage/invalid` |
| `impl/` | #84, #87 | `impl/tool-missing`, `impl/rejected`, `impl/timing-failed`, `impl/late-register`, `impl/unconstrained` |
| `repro/`, `trace/`, `lsp/`, `libs/`, `internal/` | #29, #36, #26, #1, #20 | `repro/source-changed`, `internal/crash` |

A `Diagnostic` has a project-relative `/` path, one-based line and
column (UTF-8 bytes, like `--at`), an exclusive end, severity, code,
message and related locations. Output is sorted by path, position,
severity, code and message.

Every legal construct GoHard does not implement is
`unsupported/construct` with the message "<construct> is not supported
yet, please report" (exit 2, the unit opaque): found during analysis
(`sema/unsupported.go`; today only verification units bound to an
instance path, `vunit v(tb.u)`), or met during elaboration or by a
running process (`sema.UnsupportedError`, for example `'PATH_NAME` of
a declaration in a generic package, named associations in aggregate
targets, guarded signal assignments, an implicit signal of a part of a
signal, a PSL construct the runner does not simulate, see
[PSL verification units](#psl-verification-units-66)); the run stops
there. No construct fails silently or with a generic "not
static" run-time error. The v1.0 variant naming the v1.1 milestone is
retired: v1.1 delivers every construct it named (#18, #27). Under a
standard before 2019 the VHDL-2019 constructs are not unsupported but
not allowed (`syntax/standard`, exit 1).

Exit codes: 0 clean; 1 design problems (errors, any warning with
`--strict`, unchecked units; hints never fail); 2 tool or setup failure or
an opaque unit, which wins over 1; 130 SIGINT; 143 SIGTERM. No other code
is ever returned. Output formats: text
(`file:line:col: severity[code]: message` plus
`summary: N errors, N warnings, N hints, N files`), JSON (`"schema":1`,
fixed key order: schema, status, exit, summary, diagnostics, incomplete,
error on exit 2) and SARIF 2.1.0 (`executionSuccessful: false` and
`toolExecutionNotifications` on exit 2). Diagnostics go to stdout, logs
to stderr; all output is buffered and written once; `--output FILE`
writes a temp file and renames it. `docs/ci.md` is the documented CI
example: it uploads SARIF only on exit 0 or 1, so an exit-2 run never
wipes existing GitHub alerts.

Every format prints exact duplicates once (`diag.Normalize`), so the
kernel keeps each distinct diagnostic of a run once, in the order they
first came (#101): a report in a clocked process costs memory once.
`sim.Options.Reported` is told each occurrence, and the trace holds
each as an event. Reports whose texts differ, as with `now` in them, are
all printed, so all are kept: about 0.8 kB each at the peak.

### Maps of binding indications

A binding indication, in a configuration specification, a component
configuration or a block configuration, may have a generic map and a
port map between the entity and the component (LRM 7.3.2.1). An
explicit map replaces the association by name: a generic or port that
it leaves out has the entity's default. `sema/bindmap.go` checks the
maps of a specification with its declarative part and those of a
configuration declaration after all units, with the names of the
architecture and block it configures; a use of a generic or port in it
is a reference for the editor. `hier` joins a component configuration
that has no entity aspect with the specification or the default binding
(incremental binding). If there is a port map, `hier.Instance.Local`
stands for the component between the statement and the entity: its ports
are signals of the model that are `Hidden`, in no trace, debugger scope
or path, and it goes through the same port code as every instance, so
sources, ranges, conversions and modes are checked on both sides of
it. Synthesis connects it without a module of its own. An error:
an entity aspect in an incremental binding, a port that both indications
associate, maps with the entity aspect `open`, and a generic or port of
the component that the entity of the default binding does not have
(LRM 7.3.3; `sema/relaxed` with `lenient: true`).

### Sources and initial values

The sources of a signal are the drivers of processes and the ports of
mode out, inout and buffer associated with it, of instances, blocks and
components without an entity (LRM 6.4.2.3). A port without a source has
its default as driving value. `internal/sim/sources.go` counts them for
each scalar when it builds the nets. A port that is the only source, and
an inout port whose resolution function gives the same value however
its drivers are grouped (`sim.Associative`: that of `std_logic`), share
the net of the actual, which costs nothing in the run. Any other port
has a net of its own, whose value is a driver of the actual's net
(`Kernel.up`): so the entity reads what it drives itself through a port
of mode out or buffer, and a resolution function that counts its drivers
sees one per port. `lift` computes such nets in the same cycle, the
inner ones first. `Model.Nets`, the connectivity that the editor and the
replay use, does not split them.

At time 0, before the first process runs, `initNets` gives each net the
value of its sources (LRM 14.7.5.2); a driver starts with the default of
the signal or port that its process names. It is no event and no
transaction. A conversion in a port map (`Process.Converts`: a type
conversion or a function call of one signal) runs in this step, and any
other expression that is not static, or an `inertial` actual, only in
the first delta cycle. Later in the run a conversion takes a delta cycle that the
standard does not have.

### PSL verification units (#66)

A `vunit`, `vmode` or `vprop` is bound to a design entity in its
declaration (`vunit v(e(a))` or `vunit v(e)`, IEEE 1850 7.2), or, when
it has no binding of its own, by a verification unit binding
indication (`use vunit v, w;`, LRM 2008 7.3.4) in a configuration
declaration (the configured design entity), a component
configuration or a configuration specification (the design entity the
instances are bound to; for a component configuration without an
entity aspect, the one the configuration specification of the
configured block binds them to, else the default binding). Inside it
the names of the bound entity and architecture are visible, context
clauses included (#110). Sema analyzes each unit once: an unbound unit
against the first indication that names it, in canonical order
(`sema/vunitbind.go`); naming a unit bound in its declaration, or
another kind of unit, in `use vunit` is `sema/error`. The unit holding
an indication depends on the units it names, except a unit bound to
that unit itself (a recursive design's configuration specification),
which would be an import cycle. Elaboration runs a unit's signals and
statements in every instance it is bound to (`hier.Instance.Vunits`),
named under the instance path and the unit's name and library joined
by `@` (`tb.dut.v@work.a1`, a block scope in the trace), which no label
of the instance can be; a directive's default clock is the vunit's
own. A unit bound to two different design entities, an `inherit`, and
an instance, block or generate statement inside a unit are
`unsupported/construct` at elaboration. GHDL 6.0.0 runs no vunit item
and neither GHDL 6.0.0 nor NVC 1.23.0 parses `use vunit`, so these
outcomes are hand-checked (`psl_vunit`, `check-vunit-*` fixtures).

Named property and sequence instances (with boolean, sequence,
property and const formals, also in parentheses) and `next_event`,
`next_event_a` and `next_event_e` simulate (`internal/elab/psl`); a
formal inside a larger HDL expression, nested clocks, `forall`,
`ended`, and infinite `next_a`, `next_e`, `next_event_a` and
`next_event_e` ranges are `unsupported/construct` when a directive
using them is simulated. A declaration that instantiates itself is
`sema/error` (IEEE 1850 has no recursion). A `next_event` count below
1 and an empty range whose bounds are not literals (sema reports
literal ones), and a directive whose instances expand to more than
65536 operators (P7), are `sim/runtime-error` at elaboration.

## Commands

| Command | Purpose | Owner |
| --- | --- | --- |
| `gohard check [PATH...]` | parse and analyze; `--sim`, `--tb`, `--seed N\|random`, `--repro FILE`, `--strict`, `--define`, `--allow-empty`, `--env NAME=VALUE`, `--real-env`, `--coverage`, `--replay TRACE` (see [traces.md](traces.md)), `--synth`, `--top`, `--generic` | #20, #34, #35, #29, #18, #62, #75, #100 |
| `gohard fmt [--check] [PATH...]` | format in place (temp file + rename) or check; `gohard fmt [--check] -` formats stdin to stdout with the `gohard.yaml` of the current directory's project | #32, #42 |
| `gohard parse --dump FILE` | stable tree dump | #31 |
| `gohard config check\|schema` | config diagnostics; JSON schema | #28 |
| `gohard lsp` | stdio LSP 3.17 server; `--record DIR` | #25 |
| `gohard lsp <action> --at PATH:LINE:COL` | one LSP action on the server's code path; `lsp sim` (with `--env`, `--real-env`), `lsp replay FILE` | #26, #18 |
| `gohard check --formal` | also prove or refute the assertions and cover directives of the design tops; see [formal.md](formal.md); with `--synth` also the findings of synthesis, see [synth-checks.md](synth-checks.md) | #85, #96, #103 |
| `gohard formal export [PATH...]` | write the model of the properties: `--format aiger\|btor2\|smt2`, `--top`, `--generic`, `-o OUT` | #93 |
| `gohard formal gen-tests [PATH...] -o DIR` | write a trace for each cover directive that can be hit | #96 |
| `gohard synth [PATH...]` | write the netlist of a design top: `--top`, `--generic NAME=VALUE`, `--format ir\|report\|rtlil\|json\|blif\|trace` (`trace` with `--stimulus TRACE` or `--tb NAME`, and `--dut PATH`: [traces.md](traces.md)), `-o OUT`; `--map ice40 [--device up5k\|hx1k] [--dsp]` maps it first ([techmap.md](techmap.md)); see [Synthesis](#synthesis-75) | #75, #77, #92, #99 |
| `gohard trace export --format vcd\|fst\|ghw` | export a native trace; see [Trace exports](#trace-exports) | #36, #60 |
| `gohard trace diff A B` | compare two traces; see [traces.md](traces.md) | #76 |
| `gohard coverage merge FILE... [-o OUT]` | sum lcov coverage files; see [Coverage](#coverage) | #62 |
| `gohard dap` | the simulation debugger over the Debug Adapter Protocol on stdio; see [Debugger](#debugger-68-74) | #68, #74 |
| `gohard import FILE [CORE...]` | write `gohard.yaml` from a ModelSim `.do`, Vivado `.xpr`, Quartus `.qsf`, FuseSoC `.core` or OSVVM `.pro` file (`--dir`, `--format`; CORE: more `.core` files a `depend:` may resolve to) | #2, #64 |
| `gohard impl [PATH...]` | build a bitstream with GoHard's own synthesis or GHDL and Yosys, then nextpnr, and write the implementation record (`--part`, `--constraints`, `--frontend`, `--netlist`, `--target`, `--seed`, `--freq`); see [impl.md](impl.md) | #84 |
| `gohard libs detect [--write]` | find vendor library sources | #1 |
| `gohard version` | prints `version`, `commit`, `ieee` (bundled IEEE tag and commit) and `go` lines; `unknown` when not known | #20, #39 |
| `gohard help [COMMAND]` | | #20 |

Global flags: `-p/--jobs N`, `--output FILE`, `-h/--help`. There is no
`gohard sim`: simulation is `gohard check --sim` (and `gohard lsp sim`).
Since v1.1, `--env NAME=VALUE` (repeatable) overrides
`simulation.env.vars` and `--real-env` lets the std.env natives read the
real clock and environment (#18); both imply `--sim`, and under
`--repro` both are ignored with a log line (the recorded environment
wins). The `simulation.env.*` keys (#28) take effect since v1.1. A command that is not built yet exits 2 with
`cli/not-implemented`.

### Trace exports

`gohard trace export --format FORMAT TRACE [-o OUT]` converts a native
trace (`.gohard/traces/<tb>-<seed>.trace`) to a viewer format. Every
format writes only the value each signal settles on at each time
(deltas and zero-width glitches do not appear), and the same trace
always gives the same bytes. An unknown format is
`trace/unknown-format`; a trace the format cannot hold is
`trace/invalid`. The trace is read chunk by chunk (#73), so memory
follows the size of the export, not of the trace.

| Format | Package | Keeps | Opens in |
| --- | --- | --- | --- |
| `vcd` | `trace/vcd` | four values: 0, 1, x, z (L and H read as 0 and 1; U, X, W, - and values a capture did not observe as x); enumerations as strings | every waveform viewer |
| `fst` | `trace/fst` | all nine std_logic values; VHDL type names and scope kinds as attributes | GTKWave, Surfer; "Open waveform" uses it (#36) |
| `ghw` | `trace/ghw` | VHDL types: enumerations with their literals, all nine std_logic values, integer and physical ranges, arrays with their range, records as record signals | GTKWave, Surfer, GHDL's `ghwdump` (#60) |

GHW is GHDL's format. It has no place for an instance's design unit,
the modeled mark, events or delta cycles, and none for a value that was
not observed, so a hardware capture with gaps is `trace/invalid`; a mode-view record port is an
inout port, a case-generate is an if-generate, and a for-generate whose
index is not an integer is a block. Names with a byte in 0-31 or
128-159, enumerations of more than 256 literals and array bounds beyond
32 bits cannot be written. The package documentation of `trace/ghw`
has the full mapping. "Open waveform" stays FST; GHW is CLI-only.

## Coverage

`gohard check --coverage` (it implies `--sim`) records the coverage
of every testbench it runs (#62) and writes it in lcov's tracefile
format: `.gohard/coverage/<tb>-<seed>.info` per run and
`.gohard/coverage/lcov.info`, the sum of the run's testbenches, with
one log line such as `gohard: coverage: .gohard/coverage/lcov.info: 35
of 36 lines (97.2%), 12 of 13 branches (92.3%)`. A run that stops on
a design error (an assertion, a budget) still writes the coverage of
what it ran; a run with a tool error writes neither its trace nor its
coverage. `gohard coverage merge FILE... [-o OUT]` sums lcov files of
several runs (seeds, testbench subsets) in sorted name order and
prints the same summary; it only
adds, so any order of the same files gives the same bytes. An
unreadable or invalid file is `coverage/invalid`. `SF` paths are
project-relative, so `genhtml --branch-coverage -o html
.gohard/coverage/lcov.info` runs from the project root.

* Coverable: the units of the elaborated design (the entity and
  architecture of every instance, the units they depend on and the
  bodies of those packages), without the bundled std/ieee and opaque
  units. In them every sequential statement of a process or
  subprogram, and every concurrent assignment, assertion and
  procedure call, is a line (`DA`). If and case statements and
  conditional and selected assignments (variable and signal,
  sequential and concurrent) are decisions (`BRDA`): one branch per
  alternative, an if statement's else (written or not) and a
  conditional assignment's "no condition held" included; the branches
  of a decision that never ran are `-`. A PSL `cover` directive is a
  line whose count is the number of `cover-hit` trace events its
  processes emitted: the #18 counters, not a second count. A line's
  count is the largest count of the statements and covers that start
  on it, so two covers on one line do not add up; the decisions of one
  line are numbered in source order.
* The hook: `sema.StmtHook`, installed with `elab.Design.SetStmtHook`
  after elaboration, is told each statement the interpreter runs
  (processes, concurrent statements, the subprograms they call) and
  each statement of the pure functions the evaluator interprets for
  them, plus the alternative every decision takes. It only observes;
  #68 builds on it. While a hook is installed, sema's memo of pure
  calls is off and the kernel calls every initial resolution
  (`sim.Options.Uncached`), so repeated calls and resolution functions
  count every call; both caches charge the steps of the calls they
  replace, so values, traces, diagnostics and step counts are the
  same with coverage on and off. `TestCorpus` checks that on every
  corpus run and `FuzzSim` on generated designs. With coverage off the
  interpreter and the evaluator test one nil hook per statement:
  `BenchmarkSim` stayed within noise (interleaved runs before and after
  the hook on `budget_hang`, `gc_heap` and `wait_forms`, medians -1.0%
  to +0.5%).
* Not counted: evaluation during elaboration (generic values,
  constants, the warm-up call of each resolution function), so a
  function only elaboration calls shows as not run; the native ieee
  bodies. The statements of an if or case generate alternative that
  was not chosen are coverable and show as not run. A PSL `assert`
  directive is not a line. The language server does not show
  coverage yet (the "Show coverage" command of #62's proposal).
* Determinism: counts are a function of the run (P1), so the files are
  byte-identical across reruns and at `-p 1` and `-p 16`
  (`testdata/cli/check-sim-coverage` and its neighbours,
  `TestCoverageReruns`); `gohard coverage merge` of the per-testbench
  files gives the bytes of `lcov.info`. Each seed's run has its own
  file, since a seed that changes the in-delta order of a racy design
  may change its counts.
* Answer key: every simulating corpus design has `golden/coverage.info`
  (seed 0, hash `coverage_sha256`, `tools/oracle` section `coverage`);
  those of `wait_forms`, `hier_generate` and `psl_simple` were checked
  by hand against the sources. `TestFormsCoverage` pins every statement
  form against hand-worked counts, and `TestGenhtml` (CI job `genhtml`)
  has lcov 2's `genhtml --branch-coverage` read the goldens without a
  warning.

## Synthesis (#75)

`internal/synth` turns the model of `internal/elab` into the RTL IR. It
defines no operator of its own: the simulator's evaluator (`sema`,
`eval`) runs each process once, with symbols for the values of signals
(`eval.Symbolic`). An operation on known values folds as in simulation;
one on a symbol becomes a cell (`ops.go`, `gates.go`), or runs the VHDL
body of the function with symbolic arguments. A branch whose condition
is a symbol runs both arms and joins them with multiplexers.

* **Registers.** A clock edge condition opens a clock domain. What a
  process assigns in it is held otherwise: a register with its enable,
  its asynchronous resets and its declared initial value. Outside a
  domain, what a path does not assign is held by a latch, with the
  warning `synth/latch`.
* **Memories.** An array that is indexed by a signal, written only in
  clock domains and never used as a whole is one memory cell. A signal
  is read as before the edge, a variable or shared variable as after
  the writes that ran.
* **Inference.** `internal/rtl/infer` finds synchronous resets, clocked
  memory reads, state machines, multipliers with their adders, counters
  and shift registers ([inference.md](inference.md)).
* **Modules.** One module per entity, architecture and generic values
  (and port shapes); instances share it. Encrypted units, components
  without an entity and `synth.blackboxes` are black boxes; the
  stand-ins of `simulation.models` are never synthesized.
  A block, and the component that a binding's port map stands between,
  is no module: its port is another name of the actual, or a net of its
  own if the index ranges or known initial values differ.
* **The world.** Text between synthesis-off pragmas is blanked before
  analysis, keeping positions (`Strip`). Constants may read files, as
  in simulation.
* **Limits.** `synth.step_budget` bounds the evaluation, loops
  included; past it the design gets `synth/budget-exceeded`.
* **Diagnostics.** What is no hardware is `synth/unsupported` at the
  statement or name to blame; a combinational loop is found on the
  flattened IR and is an error, like two drivers of a net.

In the language server (#97) `server.Synthesizer`, implemented by
`internal/ide`, does this for a snapshot: `Synthesis` returns the
diagnostics of `gohard check --synth`, and the other methods the
hardware hovers, lenses and state machines. The State starts it after
the first load and each save, as background work of one top per slice
that every request goes before and every edit drops; reopening the same
text starts it again, from the kept result. `ide.Hardware` keeps a top
while the units it reaches are the same objects in the new analysis
(sema reuses unchanged units) and the configuration is equal; a design
that read a file is made again. `TestIncrementalHardware` compares it
with a fresh analyzer after each of a run of edits, and the server's
quiescence fuzzer its diagnostics with `gohard check --synth`. After the diagnostics are out, `Estimate` maps the tops of iCE40
targets as more background work, one `techmap.Mapping` step per slice
(`estimate.go`); each cell counts for the instances its scope names.
Later work plugs in here: implementation results (#87) as parts of the
lens in `hwview.go`. The proofs of #103 ([synth-checks.md](synth-checks.md))
run on demand and never on save: `gohard check --synth --formal` and the
command that proves the properties of a design.

The gate is agreement with the simulator ([semantics.md](semantics.md)):
the tests simulate each `testdata/synth` design, random processes,
`neorv32_cpu` running random programs and a NEORV32 system with random
inputs, and replay the trace on the IR (`rtltest.Replay`). `TestGate`
changes one cell at a time and expects a disagreement. `go test
./internal/synth -run Survey -survey open-logic|poc|surf` lowers every
entity of a library and prints what fails.

## Debugger (#68, #74)

`gohard dap` debugs one testbench run, or a finished trace, over the
Debug Adapter Protocol on stdio (Neovim through nvim-dap, VS Code
through its extension; see [editors.md](editors.md#debugging)). The
adapter analyzes the project of its working directory as `gohard check
--sim --tb TB --seed N` does, with the same configuration, std.env
environment and run directory, and refuses a design with errors.
Besides the analysis cache it writes no file, except the trace, repro
and run information of a fork.

* Position: a point of a run is a kernel cycle and a statement in it,
  or the cycle's end. Statements are counted by an `elab.DebugHook`
  (`simrun.Options.Hook`), which may halt the run before one executes
  (`elab.ErrHalted`). Statements of pure functions are not stops;
  procedures, impure functions and the functions the interpreter runs
  itself are (`elab.Interpreted`).
* The head: a session keeps one run, which only goes forward, by
  whole cycles, and is never halted. Its trace, statements per cycle
  and reports go to a history (`simrun.Options.Tap`), in which breakpoints
  by delta or time, data breakpoints and "who drove this" are looked
  up without running anything.
* Checkpoints: every 64 kernel cycles (`simdbg.Interval`) the head is
  cloned (`sim.Kernel.Clone`, whole; the files written so far with
  it). They share `debug.checkpoint_bytes` (1 GiB) by a deterministic
  size estimate (`Kernel.Size`); past it the session thins them to
  log-spaced distances from the newest, and always keeps the start
  and the newest.
* A move finds its target in the history, or for statements by
  replaying a cycle, and lands on it: restore the latest checkpoint
  before it, run whole cycles, then halt a throw-away clone at the
  statement. So a step back replays at most 64 cycles while the grid is
  whole, and reverse equals forward because both are the same replay.
  `simdbg.Session.Cost` counts the restores and cycles.
* The complete state: `Kernel.AppendState` encodes everything a run's
  future depends on (nets, drivers, queues, process frames and
  variables, access objects, files, protected objects, random state)
  canonically. `TestStateFields` in `sim` and `elab` lists every field
  of the state structs as encoded or not with the reason, so a new
  field fails the test until it is classified.
* Causes: `Session.Why` finds the last event of a signal and names the
  process and statement that scheduled it, or "modeled" for a model
  without source; a value a force of a fork set has no process.
  `Cone` goes on through the signals that process's code reads
  (`elab.Reads`).
* Alarms: a glitch is a value that comes and goes within one time
  step. The race alarm runs the testbench a second time to find where
  the order of processes matters (`simrun.FindRace`), then stops there.
* Post-mortem: `simdbg.Post` fills the history from a trace file. The
  first move that needs code starts a session, runs it, and uses it
  only if it records the same trace.
* Forks: a fork is a new run with `simrun.Options.Forces`, forces
  applied between kernel cycles from the stop's time and delta on. The
  repro header records them and the fork's number, which names its
  files (`repro.ForkName`).
* Protocol: `dap.Server.Handle` takes one message and returns the
  messages to send; the shell reads a frame (the LSP base protocol,
  `jsonrpc2.ReadFrame`) and writes the answers before it reads the
  next, so no goroutine is involved and a move cannot be paused.
  Threads are the processes the interpreter runs (`threadId` is the
  model index plus one); values are written as messages write them
  and cut at 4096 bytes. A frame in a bundled std/ieee file has no
  path but a `sourceReference` (its place in `stdlib.Files` plus one)
  that the `source` request answers with the bundled text.
  `gohard/why` (`signal`, `depth`) and `gohard/goto` (a time and delta
  or a statement) are GoHard's own requests. A move that no execution
  request asked for (a console `goto`) sends `continued` before
  `stopped`.
* Tests: `TestReverseIsForward` (`internal/simdbg`) walks every
  simulating corpus design with random moves at every granularity and
  requires each reverse step to land on the state, compared by
  `AppendState`, that a run straight to that point has; a failure
  prints its seed (`-simdbg.travel`). It also bounds the cost.
  `TestDebuggingKeepsTrace` requires the trace bytes, status and
  diagnostics of the run without the debugger.
  `TestEveryChangeHasACause` resolves every change of every corpus
  trace to a source line. `TestDAPTimeTravel`, `TestDAPFork` and
  `TestDAPPostMortem` (`cmd/gohard`) drive the built binary over real
  pipes with the requests nvim-dap and VS Code send.
* Limits: no pause, no setting of values outside a fork, no release
  of a fork's force; composite values are one line of text; columns
  are UTF-8 byte columns. A cone does not follow a signal that a
  called procedure names itself. Checkpoints are whole copies, so a
  large design holds few of them and its steps back replay more.

## Files GoHard writes

* `.gohard/traces/<tb>-<seed>.trace` and `<tb>-<seed>.repro.json` (#29,
  #36), and `<tb>-<seed>.fork-<n>.trace` and `.repro.json` for a fork
  made in the debugger (#74); the folder is not configurable. Source paths in a repro header
  are clean slash paths below the project root. A file outside the root
  named on the command line is not recorded, and a repro file with such a
  path is `repro/invalid` (#138).
  Upper-case letters in `<tb>` are escaped like other unsafe bytes
  (`\Foo\` is `%5C%46oo%5C`), so names never collide on a
  case-insensitive file system.
  Since v1.1 a repro header also has `env` (the std.env epoch, the
  names of the variables in `hidden`, and `real`) and, when the design read project files,
  `inputs`: the sha256 of every file it read, or `""` for one it looked
  for and did not find, and, when it listed project directories
  (std.env `DIR_*`), `listings`: per directory (`.` the root) the
  sha256 of its sorted entry names (`env.ListingSHA256`, `.gohard`
  left out), or `""` for one that did not exist. `--repro` refuses a
  recording whose inputs or listings differ (`repro/source-changed`)
  or that was made with `--real-env` or with variables
  (`repro/non-reproducible`). A replay (#100) has `replay`: the paths
  and sha256 of the trace and map, the gap policy, the setup time and the
  generics; its files are named `<tb>-<seed>.replay.*`. The values of variables are never written,
  because one may be a secret (#138). A `--real-env` trace has the header line
  `reproducible no` after `end` (it needs no `gohard-trace 2`), and
  `corpus`/`tools/oracle` refuse it as an answer key.
* `.gohard/traces/objects/<sha256>`: the chunks of the traces (#73). A
  run is stored as it goes: every 65,536 changes and events become one
  chunk, named by the sha256 of its canonical text and stored once
  however many traces hold it, so the seeds of a race-free design share
  all of them. The `.trace` file then lists its chunks and their root
  hash; a trace of at most 4,096 entries is its canonical text alone.
  Copy `objects/` along with a trace. Writing a trace again removes
  the chunks only its old file named. While a run is storing chunks a
  `<name>.trace.part` marks it and nothing is removed. A run stopped by
  SIGINT or SIGTERM removes its mark and the chunks it stored (#101),
  unless another run is in progress; a second signal, or main's grace
  period, ends that early. A killed run leaves both. While a run stores
  chunks it shares a lock on `objects/.lock` (`env.Locker`), which ends
  with its process. The next run that stores chunks gets the lock alone
  if no other run is in progress: then it removes all marks and what no
  trace file names. A run on a file system without locks cannot tell a
  killed run from one in progress, and leaves its chunks. Without any run
  in progress `.gohard/traces/` can be deleted. Nor is
  anything removed while a trace file in the folder is damaged or of a
  later version, since its chunks are not known. Trace files
  of older versions (`gohard-trace 1` text) are read as before.
* `.gohard/run/<hash>/` holds the files a design wrote during a
  `gohard check --sim` run (#18), at their project-relative paths.
  `<hash>` is the first 16 hex digits of the sha256 of the run's
  identity (standard, testbench, seed, defines, budgets, models, the
  gohard.yaml and source hashes, the environment), without the gohard
  build, so a `--repro` by another version writes to the same folder.
  The writes stay in memory (`env.Overlay`) until the run ended,
  failed and cancelled runs included (files the design never closed
  are closed implicitly); the folder is then replaced whole, so it
  holds exactly that run's output. The race re-run and editor runs
  never write it.
* The design's file sandbox (#18): a design reads the project below the
  root (its own writes first) and writes only to the run folder. A name
  outside the root, inside `.gohard`, reached through a symbolic link
  that leaves the root or enters `.gohard`, or naming a directory, is
  `NAME_ERROR` at `FILE_OPEN` in every mode. Editor runs read the same
  project view (each file once per run) and drop their writes; `lsp
  replay` runs read no project file.
* `.gohard/coverage/<tb>-<seed>.info` (named like the trace) and
  `.gohard/coverage/lcov.info`, the sum of the run's testbenches, under
  `gohard check --coverage` (#62); the folder is not configurable.
* `.gohard/impl/<target>/` under `gohard impl` (#84): the bitstream,
  `record.json` and the tools' own files and logs
  ([impl.md](impl.md#results)).
* `.gohard/crash/<hash>.txt` on an internal crash (#20).
* `.gohard/cache/` under the project root: the on-disk analysis cache
  (#37, see below), written by `gohard check` and the language server
  (`gohard lsp` and `gohard lsp <action>`; not `lsp replay`). The
  folder is not configurable.
* `DIR/<n>.jsonl` for `gohard lsp --record DIR` (#29).

## Analysis cache (#37)

One cache folder per project root, `.gohard/cache/`, holds syntax
entries (`syntax/<key>`: a file's parse result) and semantic entries
(`sema/<key>`: what one unit job of sema produced, its declarations,
regions, references, typed expressions, statements and diagnostics),
plus `index`. It only ever changes speed, never results, and prints
nothing.

* The whole-cache key is the GoHard build (version, commit, and a
  SHA-256 of the executable's content from `cmd/gohard`, computed once
  when a command first opens the cache, so two builds with the same
  version, commit, size and time, as in the nix store, never share
  entries; an executable that cannot be read runs without the cache),
  the entry schema
  (`sema.CacheSchema`: the codec schema, the bundled sources, the
  entry format), the VHDL standard, the hash of the configuration sema
  sees (`config.Config.Identity`: every value and the position of
  every key the file set, since diagnostics point at key positions),
  `psl.comments` and the kinds.yaml hash (`cst.KindsHash`, from
  `tools/genkinds`). A mismatch, or any damaged file (each file
  carries the whole-cache key, its own key and a CRC-32C), throws the
  whole cache away; it is rebuilt silently. A folder that cannot be
  written means no cache. Files are written to a temp file and
  renamed; past 4096 entries of a kind, opening removes the older
  half, and a store keeps one entry per file and unit it writes.
* A syntax entry is keyed by the file content, the kinds.yaml hash,
  the standard, the psl settings and the conditional-analysis values.
  A restored tree is used only when it checks out on its own: it is
  consistent (`cst.Green.Consistent`: IDs, widths and kinds match the
  content), spells the file byte for byte and holds offsets inside
  it. Otherwise, or on any decoder panic (also of a semantic entry),
  the cache is thrown away.
* A semantic entry is keyed by the unit's node ID (its tokens, the
  trivia lengths and the line breaks, without comment text), the
  conditional-analysis values and step limit, the unit graph (every
  file, unit and library of the session, with levels and
  dependencies) and the keys of the units it depends on; the entry
  also lists the other units it read (readable lookups and the owners
  of objects it points at) with their keys, which must be unchanged
  for a hit. The soundness argument is the unit's node ID plus the
  keys of its dependency closure (`Unit.Deps`, recomputed every run):
  the tests prove those parts (dropping the node ID's tree or a
  dependency key makes `TestCacheSameLengthCode` and `TestCacheEdits`
  fail). The unit graph and the recorded reads are a second line of
  defence for reads outside the `Deps` closure; no known input needs
  them, and no test proves them necessary. An entry whose stored text
  holds comment text also needs
  the texts of its files unchanged (the text key). Hover and other
  queries read comments from the current tree, so they always see the
  current text.
* Entries are encoded with the bundle codec in a cache mode: objects of
  the bundle, of the session (files, units, libraries) and of other
  entries are references by owner and number, red nodes and tokens
  are paths from their file's root. Restored units go through the same
  phases across units as analyzed ones. Encoding runs in the unit's
  job, after its analysis.
* `testdata/cli` fixtures run with a cold, warm and corrupted cache at
  `-p 1` and `-p 16`; `TestCacheCorpus` and `TestCacheEdits` (sema)
  and `TestDiskCache` (ide) compare cached and uncached results on
  every corpus file.

## Incremental analysis (#53)

The language server analyzes the whole project on every edit and
passes the previous result as `sema.Input.Prev`; `internal/sema/incr.go`
reuses what the edit cannot change.

* P3 decision: the `File`, `Unit` and `Library` objects of a result,
  decoded or analyzed, are immutable once its analysis returns, so
  later results share them read-only. An analysis that reuses an
  earlier result writes only objects it made; every result is still a
  complete value of its own snapshot, and no result for an older
  snapshot is ever published. The peak RSS of the large project's warm
  session (`tools/bench`) may grow at most 1.5x.
* Reuse needs the same file paths, configuration, tool version and
  step limit, the same unit graph (libraries, `Deps`, levels,
  duplicates and cycles, built on fresh shells of every unit and
  compared) and no opaque, unchecked or modeled unit; anything else is
  a full analysis. The units of the edited files are dirty, and so,
  up to a fixed point, is every unit that depends on a dirty one:
  through `Deps`, a unit its job read, an architecture its late
  references looked up, a unit of the same file (a file's units share
  its `File`), or a library its `use L.all` names that holds a dirty
  unit. Clean units, their files and libraries are the previous
  result's objects; dirty units are restored from the on-disk cache or
  analyzed, and not stored (full analyses write the entries).
* The checks across units run on every unit every time and write
  per-session tables, never a unit. Static checks run per unit with
  the unit's own evaluator caches, so a unit's result depends only on
  the unit and what its evaluation read; a clean unit whose static
  reads (package bodies, deferred constants) are clean keeps its
  result.
* A body-only edit (an architecture or a package body) re-checks the
  edited file's units and the few units that point into them; an edit
  of a declaration other units see re-checks those units too.
* `TestIncrementalEdits` (sema) and `TestIncrementalAnalyzer` (ide)
  replay random edit sequences on the corpus and NEORV32 and compare
  every result with a full analysis of the same snapshot (sema:
  diagnostics byte for byte and the whole object graph, and the
  previous result unchanged). `FuzzLSPReplay` compares every file's
  diagnostics after an edit stream; its `sig-*` inputs change
  declarations that other files see.
* `TestIncrementalRules` (sema) has a small design in which each of
  these rules decides the result: a static read of a function body
  and of a deferred constant, a late architecture reference, `use
  work.all`, a unit of the same file, and a vunit, whose job writes
  its file's PSL expressions (#110). `TestIncrementalEdits` also
  replays short random sequences on it; both fail when any one of
  these rules is removed. The rule for a unit's job reads outside its
  `Deps` is defence in depth, as the on-disk cache's recorded reads
  are: no known input needs it.

## Language server (#25, #26)

`internal/server` is `Step(State, Event) -> (State, []Effect)` with a
queue ordered by virtual time, priority and sequence; each Step costs
one virtual millisecond, so the 5 s no-progress rule is a step bound.
`server.Driver` is the shell: it runs queued events one at a time and
performs effects through the env doors; before each step `Serve`
queues every client message already read, so a cancel or an edit
reaches running work at the next slice boundary. A `--record` session
stores each input with the core step it arrived at (plain JSON-RPC
lines for input that arrived while idle, `"$gohard"` entries
otherwise, and for bodies that are not JSON), so the output is a
function of the session file and the project files and `gohard lsp
replay` reproduces it byte for byte. The session also holds every
`gohard.yaml` read (a save reloads it), every reread of the project
files after the first load (a save of a VHDL file, or
`workspace/didChangeWatchedFiles`, which the server registers for
`**/*.vhd`, `**/*.vhdl` and `**/gohard.yaml` when the client supports
dynamic registration) and every request the
transport skipped unread (answered with InvalidRequest), and its
folder is the one the first initialize request names, wherever that
request is. Failing harness sessions embed
their project files and test analyzer, so a seed replays on its own.
Every response and publish is followed by the notification
`$/gohard/snapshot` with the snapshot ID. Features come from a
`server.Analyzer` (pure tasks over a whole-workspace `Snapshot`, byte
offsets, cross-file locations). `internal/ide` implements it on sema
and resolve (`ide.New`, wrapped by `server.WithFormatting`, is the
analyzer of `gohard lsp`): it analyzes each snapshot in memory in
bounded slices (plan, parse, analyze), reuses parse trees and results
across snapshots without changing slice counts or values, and its
`ide.Analysis` is the query layer of every feature. `ide` implements
the interface `server` defines, so it imports `server`; `server` never
imports it. The implementation records (`.gohard/impl/*/record.json`) are
documents of the snapshot like the VHDL, so what `ide` shows of them is
as reproducible as the rest and is stale with the edit that makes it so
(#87). `gohard lsp <action>` runs the action as an in-memory
session on the same code path (`server.RunAction`).

The waveform viewer (#76) is a second peer of the state machine. The
core (`wave.go`) holds a `wcp.Client` and asks for a connection, bytes
to send and an FST export through effects; the Driver
(`wavedriver.go`) has the `Net` connection and queues what arrives as
events. A recorded session has those events (`"$gohard":"waveform"`),
so it replays without a viewer. `server.Waves` relates a run's trace to
its source: the declaration of each signal and the processes that drive
and read it, from the elaborated model.

Navigation (hover, definition, references, rename) is `resolve` over
the snapshot's sema result. A declaration and its completions (body,
full constant, package body, and a subprogram's parameters and
generics in both) are one entity for references and rename. Bundled
std/ieee locations carry the core URI `gohard-bundle:///<path>` and
their own line index (`server.Location.Lines`). That URI never reaches
the client: the first outgoing message naming one makes the Driver
write the bundled files, read-only (0444) and checked against their
integrity hashes, to `$XDG_CACHE_HOME/gohard/bundle/<key>/` (falling
back to `~/.cache`, `%LocalAppData%` or `~/Library/Caches`;
`stdlib.CacheRoot`) and send their `file://` URIs, and every client
message naming a file there is mapped back to the bundle URI, so an
opened copy is the bundled unit, never a `work` file. When the cache
cannot be written the client gets one `window/showMessage` error and
bundled locations are left out. A port or generic of a component
is renamed with that of the entity it is bound to by default, and the
other way round. A rename is refused (the server
answers RequestFailed, `gohard lsp rename` exits 2) for bundled,
predefined and library names, declarations of opaque units, stand-ins
named like an opaque unit, and extended identifiers; each use site
keeps its letter case.

Semantic tokens (#55) come from `ide.Analysis.SemanticTokens`, a
pure function of the snapshot's analysis: the tokens of a whole
document as byte spans, sorted and not overlapping. The server
splits them per line and encodes them in the negotiated encoding
(`server.EncodeTokens`); a range result is the slice of the full
result that overlaps the range, and a delta is computed against the
last full or delta result of the document, which the State keeps
(result IDs are a counter, dropped on close), so a replay gives the
same IDs and edits.

Signature help and inlay hints (#56) are `resolve` queries, like
navigation. Both find calls in the syntax tree, not in sema's typed
expressions, which do not hold every expression (an index constraint,
a loop range), and take the overloads of a call from the reference sema recorded at the
call's name, the one hover and definition answer from, so the three
agree. A generic or port map gives the formal list of its unit; for a
package instance, whose associations sema does not keep, the generic
list of the uninstantiated package, paired by position.
`resolve.Hints` is a pure function of the sema result and the kinds
turned on (`inlay_hints.*` in the snapshot's configuration): parameter
names pair each positional actual of a call with the parameter at its
position and each of a map with the formal sema matched to it, types
come from the declarations, and values from static evaluation with a
fresh evaluator per declaration. The values of one request share one
budget of 1,000,000 steps (P7), spent in source order from the start
of the file, so a request costs at most one editor evaluation however
many constants the file has, and a hint does not depend on the range
asked for. Each hint sits on a token boundary. With every kind off the
analyzer answers without waiting for the analysis. A change of the
`inlay_hints.*` keys sends `workspace/inlayHint/refresh` to a client
that supports it.

The generated code actions (#57, `internal/ide/generate.go` and
`testbench.go`) are pure functions of the snapshot's analysis, like
the quick fixes: Instantiate entity, Declare component and Complete
port map (`refactor.rewrite`) and Create testbench (`source`). They
find their statement in the syntax tree and their entity in sema's
libraries. Every text they write is laid out by the formatter: an
edit is the replaced range of the edited document after
`format.Range` over it, a new file `format.Format` of its text, both
with the snapshot's `format.*` keys. Declare component looks up each
name the entity's generic and port declarations use (the entity's
sema refs, and the characters of their string literals) at the place
of the new declaration, and adds the `use` or `library` clause that
makes it denote the same declaration there. Create testbench is a
`CreateFile` resource operation (`server.FileEdit.Create`, sent as
`documentChanges`), offered only when the client's initialize names
`create` in `workspace.workspaceEdit.resourceOperations`; the server
passes that to `Analyzer.CodeActions`. `TestGeneratedTestbench` (ide)
checks on every entity of the corpus and of generated designs that
the testbench is formatted, adds no diagnostic, simulates to its end
without a budget overrun, and that the three rewrites restore its
instance; `TestGeneratedTestbenchCorpus` (cli) runs the testbenches of
the clocked corpus entities through `gohard lsp codeaction` and
`gohard check --sim`.

## VHDL-2019 in v1.1 (#18, #27)

v1.1 is the release under test (`corpus.Release`); the corpus designs
`prot_cond` and `gc_heap` (milestone v1.1) run against their
`expected` outcome like the v1.0 designs. Under `standard: "2019"`
GoHard analyzes and simulates:

* 64-bit `INTEGER` (`integer'low` = -2\*\*63, as NVC; older standards
  keep 32 bits), conditional `return ... when`, inferred constraints,
  generic maps on subprogram calls, `'IMAGE` of composite types.
* Protected types: generic clauses (mapped when the variable is
  declared, `type x is new pt generic map (...)`, a header generic map;
  each object binds its own generics), arrays and records of protected
  types and pointers to them, protected types built from others,
  `private variable` and method aliases, protected-type and pointer
  parameters on functions, shared-variable ports.
* `'PATH_NAME`, `'INSTANCE_NAME` and `'SIMPLE_NAME` in simulation (LRM
  16.2.5), protected-object prefixes included (`:tb:sv:m[integer,bit]:`;
  an allocated object is named in the running process, `:tb:_p0::z`).
* std.env 2019: date and time (`simulation.env.epoch` plus simulated
  time, UTC), `GETENV` (`simulation.env.vars`, `--env`), `VHDL_VERSION`
  and `TOOL_*`, `DIR_*` (project-relative, sorted listings), call path
  and `FILE_*`, the VHDL assert counter and format API, and the PSL API
  (`PslAssertFailed`, `PslIsCovered`, `PslIsAssertCovered`,
  `Set/GetPslCoverAssert`, `ClearPslState`, an epoch per clear). PSL
  failures count like VHDL assertions (dropped when their severity is
  disabled, counted by `GetVhdlAssertCount`, in the status JSON
  `asserts` key), as in NVC 1.23. `std.reflection` is complete.
* Garbage collection of unreachable access-type objects (#27); it is not
  visible in VHDL and never changes a trace.

v1.1 changes to the v1.0 locked outputs are additive only: new
diagnostic codes, the `asserts` key and new trace header lines; the
trace magic stayed `gohard-trace 1` until #73. Each feature has a case under
`testdata/conformance/<feature>/` (CST round trip and simulator output,
with an NVC 1.23 recording where NVC supports it).

## Test data

| Path | Contents | Owner |
| --- | --- | --- |
| `testdata/cli/<case>/` | `cmd`, `want.exit`, `want.stdout`, `want.stderr`, optional `in/`, `stdin`, `want/`; run in-process at `-p 1` and `-p 16`, each with a cold, warm and corrupted analysis cache (see its README) | #20, #37 |
| `testdata/lsp/<action>/<case>/` | `gohard lsp <action>` fixtures | #26 |
| `testdata/parse/<rule>/` | one valid file with a tree dump, one invalid file with an error position | #31 |
| `testdata/corpus/<name>/` + `corpus.yaml` | the 24 oracle designs (#8, #27, #109, #63, #66); goldens under `golden/` | #8 |
| `testdata/conformance/<feature>/` | the #18 VHDL-2019 cases: `<case>.vhd`, `.want`, optional `.nvc.txt` and `.ghdl.txt` (see its README) | #18 |
| `testdata/fuzz/<Target>/` | saved inputs for `FuzzParse`, `FuzzFormat`, `FuzzLSPReplay`, `FuzzConfig`; `FuzzElab`, `FuzzSim` and `FuzzImplResults` keep theirs under `internal/elab`, `internal/simrun` and `internal/impl` (#58, #84), `FuzzAIGER`, `FuzzSAT`, `FuzzModelCheck` and `FuzzProof` under `internal/formal` (#85) | #30 |
| `testdata/fpga/<name>/` | the designs of `tools/oracle`'s FPGA sections (the `fpga` list of `corpus.yaml`): VHDL, constraint files, and under `golden/` the implementation records, replayable tool runs and verdicts | #84, #88 |
| `testdata/seeds/<pkg>/` | committed generator failures and LSP sessions, replayed by `go test` | #29 |
| `testdata/libs/` | pinned real libraries (OSVVM, UVVM, VUnit, regression sources) as submodules | #1, #8 |
| `testdata/stubs/` | CI-only vendor stub packages | #1 |
| `testdata/libsguide/` | the `docs/libraries.md` examples as projects CI checks | #1 |
| `internal/rtl/testdata/` | the examples of [rtl-ir.md](rtl-ir.md) as VHDL, canonical text (golden, `-update`) and RTLIL; `semantics/` holds those of [semantics.md](semantics.md) | #72, #78 |
| `internal/rtl/export/testdata/` | those examples in every netlist format (golden, `-update`), what GHDL makes of them, and one netlist of `synth_ice40` | #92 |
| `testdata/formal/` | `directives.vhd` and `samples.vhd`, PSL directives of many forms, and in `oracle/` what ABC, Bitwuzla and SymbiYosys say of them and of random designs (`tools/oracle formal`) | #93 |
| `testdata/rtl/oracle/` | how the exports behave in Yosys, Icarus Verilog, SymbiYosys and nextpnr (`tools/oracle rtl`), the iCE40 cells in Icarus Verilog, and what GoHard's own mapper makes of small designs | #92, #94, #99 |
| `internal/techmap/testdata/` | small designs for the mapper and `neorv32_cpu` as IR, made by the synthesizer (#75), and inputs that `FuzzMap` found | #99 |
| `testdata/synth/<rule>/` | the examples of the synthesizable-subset rule list ([synth-subset.md](synth-subset.md)): `top.vhd`, its `ghdl --synth` recording `ghdl.txt` and, if GoHard accepts it, its IR `gohard.ir` (golden, `-update`); `neorv32/` holds the NEORV32 recordings; `record.sh` writes them all | #67, #75 |

`-update` refreshes goldens. CI (#30) runs build, vet, test, `gofmt`,
`golines -m 80`, generated-file sync, `detlint`, fuzz-corpus replay and
every fixture on Linux, macOS and Windows, plus `go test -race` on
`jsonrpc2` and `server` on Linux. GHDL and NVC, and the FPGA tools of the
separate `.#fpga` shell, are developer-only oracles; CI compares their
recorded hashes.

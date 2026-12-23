// Command oracle records GHDL and NVC results for the oracle corpus
// (#8) and checks that the recorded results still match GoHard.
//
// It is developer-only: it is never imported by the gohard binary and
// GHDL and NVC never run in CI. Run it from the Nix dev shell, which
// pins both tools:
//
//	nix develop -c go run ./tools/oracle --update    # run the tools
//	nix develop -c go run ./tools/oracle             # check only
//	go run ./tools/oracle --update format            # one section
//	go run ./tools/oracle --update -design nvc semerr
//	go run ./tools/oracle --update -design md_resolve
//	go run ./tools/oracle --update -design protected/counter conformance
//
// Without --update the command only checks, without running any tool:
// the same check runs in CI as TestRecorded (go test ./tools/oracle).
//
// # Sections
//
// Each kind of recording is one section with a name, the corpus.yaml
// hash field it feeds and the golden files it owns. A section has a
// pure plan (what to record, from corpus.yaml and the GoHard packages),
// a record step (runs the tools, --update only) and a pure check
// (recorded results against the current GoHard output). The shared code
// writes golden files only when their bytes change, hashes them, and
// rewrites only the changed hashes in corpus.yaml.
//
//   - format (#32): every corpus file is formatted with the design's
//     format.* options; GHDL and NVC analyze the original and the
//     formatted files (NVC with the run's defines: the config's, or a
//     variant's `defines` over them), and golden/format.{ghdl,nvc}.txt
//     record that the formatted text adds no errors. Hash:
//     format_oracle_sha256.
//
//   - semerr (#34, R12): the semantic-error oracle. GHDL and NVC
//     analyze every PR-set file (the corpus designs, GHDL's testsuite
//     folder and NVC's test folder) in the analysis groups and order
//     of the projects' own drivers (each testsuite.sh between cleans,
//     the VESTS lists, run_regr.c tests, unit-test blocks; files no
//     driver names alone under 2008), and golden/semerr/*.txt record
//     per analysis each tool's exit code and error lines. The check
//     requires a GoHard error on every line both tools report one on,
//     with the known gaps listed in golden/semerr/gaps.txt (rewritten
//     by go test ./tools/oracle -run TestSemerrGaps -update-gaps; the
//     list only shrinks). Hash: semerr_sha256 in each design and in
//     the ghdl and nvc regression entries. See semerr_check.go for
//     the rules (dependency closure, cascades, syntax recovery,
//     opaque units, semerr_follows, semerr_decisions: a GoHard error
//     in a file both tools accept fails unless recorded).
//
//   - trace (#36, #8): GHDL (--vcd) and NVC (--wave --format=vcd
//     --dump-arrays) run the main run of each design with a trace
//     oracle (the design's `oracle` field), the opaque IEEE 1735
//     files left out (the stand-in replaces them), the design's
//     `inputs` in the work directory (hashed into the sources line),
//     with the design's stop_level as --assert-level/--exit-severity,
//     -fpsl/--psl when it sets psl.comments, and the expected
//     stop_time as --stop-time for a "bounded" tool result. The dumps
//     become golden/oracle.{ghdl,nvc}.txt (corpus.Oracle: settled
//     values per time under GoHard's hierarchical paths, the first
//     corpus.OracleLines changes plus a digest of all). The check
//     flags stale recordings (sources hash), requires GHDL and NVC to
//     agree on every signal both dump except those a disagreements
//     item with `signals:` assigns to one tool, and, once the
//     sequential interpreter is registered, compares GoHard's settled
//     projection (corpus.CompareOracle). Hash: oracle_sha256.
//
//   - tree (#8): the elaboration oracle. hierarchy_oracle: ghdl
//     records GHDL --disp-tree=inst as golden/ghdl.tree.txt and the
//     check compares its instances, generate iterations and blocks
//     with internal/elab/hier; "none, hand-checked" keeps a
//     hand-written golden/hierarchy.txt in hier's Dump form (generic
//     values included), compared exactly for every design of a
//     milestone corpus.Release reached (all since v1.1). Hash:
//     oracle_sha256.
//
//   - golden (#36): GoHard's own canonical trace at seed 0,
//     golden/trace.txt. It has targets only once an interpreter is
//     registered (simrun.DefaultCode); until then trace_sha256 stays
//     pending and internal/corpus reports the designs as pending.
//     Hash: trace_sha256, which is trace.Root of the golden.
//
//   - coverage (#62): GoHard's lcov coverage of the same run,
//     golden/coverage.info, for the designs the golden section
//     records. It runs no external tool; the goldens of wait_forms,
//     hier_generate and psl_simple were checked by hand
//     (testdata/corpus/README.md). Hash: coverage_sha256.
//
//   - stdlib (#33): the declaration sets of GHDL's VHDL-93, 2008 and
//     2019 std/ieee sources (lib/ghdl/src of the shell's ghdl) and of
//     NVC's VHDL-2008 sources (NVC ships them compiled only, so they
//     are read from the pinned testdata/nvc submodule, whose
//     configure.ac version must be the shell's nvc), recorded as
//     internal/stdlib/testdata/{ghdl,nvc}/<std>.txt (stdlib.RefSets).
//     The internal/stdlib tests derive the first-standard tags from
//     them and compare the 2008 view with both 2008 sets; the check
//     here verifies each file's provenance and source list. No hash.
//
//   - conformance (#18): NVC runs each #18 conformance case that has a
//     testdata/conformance/<feature>/<case>.nvc.txt (nvc --std=STD -a
//     <case>.vhd -e TOP -r, in a folder holding only the case), and
//     the file records the command, NVC version, exit code, output and
//     the case source's sha256. The check requires the recording to be
//     of the current source and command, and NVC's report and
//     assertion messages and pass/fail to equal the case's .want
//     (gohard check --sim), unless the case is pending or says
//     nvc-differs. A <case>.ghdl.txt is the same for GHDL (ghdl -c
//     --std=STD <case>.vhd -r TOP) with ghdl-differs. Start a
//     recording by creating the file empty. No
//     hash: the source hash inside each recording makes it stale.
//
//   - impl (#84, #88): `gohard impl`'s flow for each build of the
//     corpus.yaml `fpga` list. golden/<target>.replay.gz holds every
//     tool run with its files, <target>.record.json the implementation
//     record. The check runs the flow again on the replay and requires
//     the same record. Hash: impl_sha256.
//
//   - bitstream (#88): each build runs twice in separate folders and
//     must give the same bytes; golden/bitstream.txt has the hashes,
//     which show that the shell is hermetic. Hash: bitstream_sha256.
//
//   - ports (#88): the top-level ports of the netlist Yosys reads,
//     golden/ports.txt, against the names and widths GoHard derives
//     from the entity (#81). Hash: ports_sha256.
//
//   - constraints (#88): nextpnr's verdict (accept, reject or crash)
//     and messages for each file of cases/, golden/constraints.txt,
//     the reference for GoHard's own constraint checks (#82). Hash:
//     constraints_sha256.
//
//   - icesim (#107): the iCE40 bitstreams, decoded and simulated by
//     tools/icesim, against the vectors the design's testbench writes
//     under GoHard's simulator (golden/<name>.vec). The check writes the
//     vectors again and requires golden/icesim.txt to name them and the
//     recorded bitstreams. Hash: icesim_sha256. The designs with
//     `frontend: gohard` (fpga_slice.go) keep only the hash of the
//     vectors, compare several placements, and record how many faults
//     of the bitstream the vectors notice.
//
//   - fmax (#107): the netlists of GoHard and of GHDL and Yosys for the
//     same design and constraints, each placed with the seeds 1 to
//     `seeds`: cells, the median, lowest and highest clock rate, and the
//     nets of the critical paths with a place in the VHDL. The check
//     holds them to the gates of #107. Hash: fmax_sha256.
//
//   - rtl (#92): the netlists internal/rtl/export writes behave like
//     the design. The reference is the cycle evaluator. Yosys's sim runs
//     the RTLIL, JSON and BLIF of every cell kind, register, latch and
//     memory shape and of random designs, and Icarus Verilog runs them
//     with Yosys's simlib.v; testdata/rtl/oracle/<group>.txt has the
//     bits compared and unknown. equiv.txt has SymbiYosys proofs that
//     the examples of internal/rtl/testdata refine what yosys -m ghdl
//     makes of the same VHDL, each with a fault that must fail.
//     ice40.txt has their way to a bitstream. Every line has the hash of
//     the exports, inputs and outputs, which the check computes again.
//     cells.txt has the outputs of the iCE40 cells of cells_sim.v and
//     techmap.txt GoHard's own netlists beside those of synth_ice40.
//     slice.txt and unbounded.txt have proofs for the designs of #107,
//     from GHDL to the IR and from there to the netlist, and mutants.txt
//     what these proofs say about changed designs (it takes over an hour);
//     the check of the system needs the submodule testdata/neorv32.
//     It needs yosys (with ghdl and its abc), iverilog, sby, z3,
//     nextpnr-ice40 and icepack. No corpus.yaml hash.
//
//   - formal (#93): other provers agree with check --formal on the
//     corpus designs with properties (golden/formal.txt), on
//     testdata/formal/{directives,samples}.vhd and on random designs
//     (testdata/formal/oracle). ABC reads the exported AIGER file,
//     Bitwuzla the exported BTOR2 file, unrolled here, and SymbiYosys
//     what GHDL makes of the VHDL. A line has the verdicts and in which
//     step each reaches the property; the check proves the properties
//     again. It needs yosys, yosys-abc, bitwuzla, ghdl and sby. Hash:
//     formal_sha256, for the corpus designs.
//
//   - elaboration (#103): GHDL and NVC reject a signal of an unresolved
//     type with several drivers on the designs of testdata/elaboration
//     on which GoHard does (golden.txt). The check asks GoHard again.
//     No corpus.yaml hash.
//
//   - equiv (#94): a verdict for every design of testdata/synth and for
//     NEORV32: does GoHard's IR refine the netlist GHDL makes of the same
//     VHDL? See equiv.go. testdata/synth/oracle/<design>.txt has the
//     verdict, a fault that the same harness refutes and the hash of the
//     harness, which the check computes again; gaps.txt explains by hand
//     every design without agreement. It needs ghdl, yosys (with ghdl),
//     sby, yices and bitwuzla. No corpus.yaml hash.
//
// The sections impl to fmax run the tools of the .#fpga shell and
// refuse other versions than impl.Pinned:
//
//	nix develop .#fpga -c go run ./tools/oracle --update impl \
//	    bitstream ports constraints icesim fmax
//
// Several sections may feed one hash field (oracle_sha256 covers the
// GHDL/NVC traces and the --disp-tree output): the
// field is the hash over every golden file of every section that names
// it, so a section rewrites the field without knowing the others.
//
// # Hashes
//
// A hash field holds the lower-case hex sha256 over the field's golden
// files in name order, each written as its name, a newline, its length
// in decimal, a newline and its bytes (goldenHash). corpus.yaml is
// edited in place through the positions of its yaml.Node tree: only the
// hash scalar changes (or one line is added after an anchor field), so
// comments and layout are kept byte for byte.
package main

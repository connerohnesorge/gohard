// Package trace is the native simulation trace (#36): the lossless
// record of one run that is the source of truth for goldens, value
// lookup in the language server, the race check (#29) and the viewer
// exports in the subpackages vcd, fst and ghw.
//
// # Model
//
// A Trace holds a Header (testbench, seed, end time; the seed only
// names the file and is never encoded), the VHDL Types of
// the recorded signals (the nine std_ulogic values, enumerations,
// integers, reals, physical types and one-dimensional arrays of those),
// the hierarchy Scopes (instances, blocks, generates and record
// scopes: a record signal is recorded as one signal per field below a
// record scope), the Signals by hierarchical path (tb.dut.counter_q,
// the path diagnostics use), the Processes that drive them, every value
// Change with its time, delta, driving process and modeled mark, and
// the assert, report and cover Events with their source line.
// Process-local variables are not recorded. Time is in femtoseconds.
//
// The simulation kernel (#35) feeds a run to a Writer; the Recorder is
// the Writer that builds a Trace in memory, a FileWriter the one that
// stores it. Both apply simulation.dump_scope
// (InScope), sort the changes of every delta by signal path, so a
// race-free design gives the same bytes for every seed, and mark the
// values of stand-in model processes as modeled. A trace contains no
// wall time, host name or other run-dependent field: the same design
// and seed always give the same bytes (P1). The one exception is a
// --real-env run (#18), which may read the real clock and environment
// through the std.env natives: its header carries "reproducible no"
// (Header.NonReproducible), so it is never taken for an answer key.
//
// # Sources and time
//
// Header.Source says what gave the trace: a simulation of the VHDL
// (sim), of a netlist (netlist-sim) or of a netlist with delays
// (timing-sim), a formal engine (formal), a capture on hardware
// (hardware) or a replay of another trace (replay). Header.Inputs are
// the kind, name and sha256 of the files it was made from. Validate
// requires netlist-sim to name an ir or netlist, timing-sim a netlist,
// formal its formal-job, hardware its capture, and replay the trace or
// capture it replays; sim needs none, its repro file has them. A formal
// trace, and no other, names the property it refutes or covers.
//
// Time is always femtoseconds. A trace without Header.Streams is in the
// event model: a change may be at any time and delta. One with streams
// is sampled: each signal belongs to one Stream, a clock with a period
// and an offset, and changes only at delta 0 of its samples, so sample
// k of a stream is at offset + k * period and streams of different
// clocks share one time line. Formal and hardware traces are sampled.
//
// A value a capture did not observe is NotObserved ("~"), for a whole
// signal and only in hardware and replay traces. A value a formal
// engine chose freely is marked dont-care, only in formal traces. A
// Process may have its source ranges (Src), and Names maps signals of a
// netlist to RTL names, with the codes of enumerations.
//
// # Canonical text form
//
// Encode writes, and Decode reads back, the canonical text form that
// trace files (.gohard/traces/<tb>-<seed>.trace, see FileName) and
// corpus goldens store. It is UTF-8 text, one record per line, every
// line ending in "\n", tokens separated by exactly one space. Decode
// accepts only canonical input, so Encode(Decode(b)) == b.
//
//	trace    = magic header {type} {scope} {signal} {process} {name}
//	           {entry}
//	magic    = "gohard-trace" SP ("1" | "2") NL
//	header   = "testbench" SP tok NL "end" SP uint NL
//	           ["reproducible" SP "no" NL]       (--real-env runs)
//	           ["source" SP source NL]           (absent: sim)
//	           ["property" SP verdict SP tok [SP src] NL]
//	           {input} {stream}
//	source   = "netlist-sim" | "timing-sim" | "formal" | "hardware"
//	         | "replay"
//	verdict  = "refuted" | "covered"
//	input    = "input" SP inkind SP tok SP sha256 NL
//	                                             (by kind, name)
//	inkind   = "source" | "ir" | "netlist" | "capture" | "formal-job"
//	         | "trace" | "map"
//	stream   = "stream" SP uint SP tok SP uint SP uint
//	           [SP "trigger" SP uint] NL         (number from 0, clock
//	                                              name, period, offset,
//	                                              trigger sample)
//	type     = "type" SP name SP typedef NL
//	typedef  = "logic"
//	         | "enum" {SP literal}               (position order)
//	         | "integer" SP int SP int           (low high)
//	         | "real"
//	         | "physical" SP int SP int {SP unit SP int}
//	                                             (low high, units with
//	                                              multipliers, base 1)
//	         | "array" SP name                   (scalar element type)
//	scope    = "scope" SP path SP scopekind [SP tok] NL
//	scopekind= "instance" | "block" | "for-generate" | "if-generate"
//	         | "case-generate" | "record" | "package"
//	signal   = "signal" SP path SP name SP mode [SP int SP dir SP int]
//	           [SP "stream" SP uint] NL          (absent: stream 0)
//	mode     = "signal" | "in" | "out" | "inout" | "buffer" | "linkage"
//	dir      = "to" | "downto"                   (array signals only)
//	process  = "process" SP id SP path [SP "modeled"]
//	           [SP "src" SP src] NL
//	src      = tok                               (FILE:L.C-L.C, end
//	                                              exclusive, joined
//	                                              by "|")
//	name     = "name" SP path SP tok [SP "slice" SP int SP dir SP int]
//	           [SP "approx"] {SP "code" SP value SP tok} NL
//	                                             (signal, RTL name)
//	entry    = change | event
//	change   = uint SP uint SP path SP value SP proc [SP "modeled"]
//	           [SP "dont-care"] NL
//	event    = uint SP uint SP "!" SP evkind SP severity SP loc SP proc
//	           SP quoted NL
//	evkind   = "assert" | "report" | "cover-hit" | "cover-miss"
//	severity = "note" | "warning" | "error" | "failure" | "-"
//	loc      = tok                               (FILE:LINE)
//	proc     = "-" | "p" id                      (driving process)
//	value    = "~"                               (not observed)
//	         | logic                             (one of UX01ZWLH-)
//	         | literal                           (enum)
//	         | int                               (integer; physical in
//	                                              base units)
//	         | real                              (Go 'g' shortest form,
//	                                              NaN, +Inf, -Inf)
//	         | tok                               (array of logic: one
//	                                              character per element,
//	                                              left to right)
//	         | "[" {SP value} SP "]"             (any other array)
//	tok      = a run of printable ASCII other than space that does not
//	           start with '"', or else a Go-quoted string
//	quoted   = a Go-quoted string (strconv.Quote)
//	name, path, literal, unit = tok
//
// Order is canonical: types by name; scopes, signals and processes by
// path (byte order); process ids count from 1 in that order. Entries
// are ordered by time, then delta; within one (time, delta) the changes
// come first, sorted by signal path, then the events, ordered by
// process id and, within one process, in emission order. Each signal
// changes at most once per delta and never to the value it already has;
// a change by a modeled process is marked modeled. Time and delta of a
// change are the cycle in which the signal took the value; the changes
// at 0 0 are the initial values.
//
// The first line is "gohard-trace 1" exactly when the trace has none of
// the records and marks added by #73 (source, property, input, stream,
// src, name, dont-care, "~"), and its bytes are then those of every
// release before. Decode reads both; a file of version 1 is read as it
// is and never needs converting. Any other version is an error that
// names it.
//
// # Chunks and storage
//
// A trace of any length is stored, and its meaning hashed, in chunks. A
// chunk is closed after the first delta cycle that brings it to
// DefaultChunkEntries changes and events. Its canonical text is
//
//	chunk    = "layout" SP sha256 NL             (of the type and
//	                                              signal records)
//	           "keyframe" NL {change}            (the last change of
//	                                              each signal before
//	                                              it, by signal)
//	           "entries" NL {entry}
//
// so equal chunks mean the same, and a value at any time is found in
// one chunk. Root, the trace_sha256 of the corpus, is the sha256 of
//
//	root     = "gohard-trace-root 2" NL
//	           "header" SP sha256 NL             (of the text up to the
//	                                              first entry)
//	           {"chunk" SP sha256 NL}
//
// and does not depend on how the trace is stored, or on the platform.
//
// A FileWriter stores the run as it goes: it holds the open chunk, one
// delta cycle and the last change of each signal. Closed chunks go to
// ObjectsDir next to the trace file, named by their hash, so equal
// chunks of several traces are stored once. An object is
//
//	object   = "gohard-chunk 2" SP codec NL bytes
//	codec    = "packed" | "text"                 (pack.go; the text)
//
// The trace file is then a manifest: MagicChunked, "root" SP sha256
// SP sha256 (the Root and the hash of the chunk lines), one line "chunk" SP sha256 SP changes SP events SP time SP delta SP
// time SP delta (first and last entry) per chunk, and the text up to
// the first entry. A trace of at most InlineEntries entries in one
// chunk is stored as its canonical text. Open reads every form; its
// Reader checks the root at once and the hash of a chunk when it loads
// it, and holds one packed chunk.
//
// # Exports
//
// An Exporter (vcd.Exporter, fst.Exporter, ghw.Exporter) converts a
// Trace, or a Reader chunk by chunk (Export), into a viewer format.
// Exports keep only the value each signal settles on at each time
// (Settle), so deltas and zero-width glitches do not appear.
package trace

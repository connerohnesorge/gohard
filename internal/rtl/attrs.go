package rtl

// The annotations that connect the properties of a design with the
// formal model (internal/formal/model). They change nothing for anyone
// else.
const (
	// AttrMonitor is on the net of a register that watches a property.
	// It keeps its power-up value until the reset of the design is over.
	AttrMonitor = "gohard.monitor"
	// AttrSample is on the net of a register that holds the value which
	// its D had at the last clock edge. Before the first edge it is the
	// value that D had at the start.
	AttrSample = "gohard.sample"
	// AttrExact is on the net of a register that is no hardware: it
	// starts at its Init whatever the target does.
	AttrExact = "gohard.exact"
	// AttrImplied is on the net of a register, and on a memory, whose
	// power-up value is only the default of its type: the declaration
	// does not write one.
	AttrImplied = "gohard.implied"
	// AttrStarts is on the net of a signal that logic drives although its
	// declaration writes a value. It is that value. The signal has the value in
	// a simulation until its drivers have run for the first time.
	AttrStarts = "gohard.starts"
	// AttrAlive is on a net that is 1 for ever, from some step on, on a
	// run that violates a liveness property. The net has the name of the
	// property with AliveSuffix.
	AttrAlive = "gohard.alive"
	// AttrStrong is on a property that has such a net: without the net
	// the cell is not all of it.
	AttrStrong = "gohard.strong"
	// AttrWatchers is on a property: how many registers with AttrMonitor,
	// AttrSample or AttrExact it depends on. A pass that loses one would
	// leave another property (Module.LostWatcher).
	AttrWatchers = "gohard.watchers"
	// AttrRestrict is on an Assume that does not apply when its module
	// is used inside another design.
	AttrRestrict = "gohard.restrict"
	// AttrSafety is on a property of which the cell is only the part
	// that fails at a clock edge; the value is why the rest is missing.
	AttrSafety = "gohard.safety"
	// AttrFirst is on a property that counts from the first clock edge,
	// and not from every one: it matters whether the reset is before it.
	AttrFirst = "gohard.first"
	// AttrCheck is on a property that no source has and that decides a
	// finding of synthesis: the diagnostic code (#103). AttrArgs are the
	// arguments of its message, separated by ArgSep, and AttrGroup is
	// what the property says about them, for a check that needs several.
	AttrCheck = "gohard.check"
	AttrArgs  = "gohard.args"
	AttrGroup = "gohard.group"
	// AttrInner is on an Assume or Assert that was the assumption of an
	// instance before the design became one module.
	AttrInner = "gohard.inner"
	// AttrMessage and AttrSeverity are the report text and the severity
	// of a property, and AttrPSL is on those that are PSL directives.
	AttrMessage  = "gohard.message"
	AttrSeverity = "gohard.severity"
	AttrPSL      = "gohard.psl"
)

// ArgSep separates the values in AttrArgs and AttrGroup.
const ArgSep = "\t"

// AliveSuffix ends the name of a net with AttrAlive.
const AliveSuffix = "$alive"

// HardwareSuffix and ListedSuffix end the names of two nets beside a
// property about a sensitivity list: what the logic of the process
// computes, and the signals in the list.
const (
	HardwareSuffix = "$hardware"
	ListedSuffix   = "$listed"
)

// AntecedentSuffix ends the path of a cover of the left side of an
// implication: the rest is the path of the assertion. No name in VHDL
// ends like this.
const AntecedentSuffix = "$if"

// NoteUnchecked is the Kind of a Note about a property in the source
// that the design does not have; its attribute AttrSafety says why.
const NoteUnchecked = "unchecked"

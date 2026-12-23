// Package model says what an RTL design means to a proof (#85): it
// turns package rtl's IR into a transition system (package ts) under
// docs/semantics.md.
//
//	m, err := model.Build(d, d.Top, model.Options{})
//	bits, err := m.Blast(limit)
//	r, err := mc.Check(bits.Graph, 0, mc.Options{})
//
// # Time
//
// The reference is package cycle: a sequence of instants, at each of
// which some inputs change and the design settles. Two encodings of it
// exist (Q4).
//
// In the Instant encoding a step is one instant. Clocks are free inputs
// like any other. The system remembers the level of each clock and what
// each register and memory port would load, and a step first applies
// the edges it finds.
//
// In the Cycle encoding a step is one period of the only clock: the
// inputs change while the clock is idle, then the edge comes. It is for
// the designs of which plan shows that it loses nothing, by conditions
// that every such design has to meet and not by a list of exceptions:
// one clock input, no latch, no property that reads the clock, state
// that changes at one of the two edges only, and asynchronous resets
// that are inputs or depend on registers. Such an input can be active
// between two edges without being so at either, so each step starts with
// a pulse of it, which is one more free input. If prev and the like may
// see the inputs of time 0, those are free inputs of the first step too.
//
// An asynchronous reset may also change at the very moment of the edge.
// If that can do what no change before or after the edge does, as when a
// register samples it, its value at the edge is another free input. A
// register that it resets then sees the signals between the two change
// one after the other (mixer). With Options.Still both encodings leave
// such runs out, and those in which the declared value of a signal that
// is no register resets or clocks something at time 0 (builder.starts).
//
// Within an instant, registers may clock or reset each other. Every
// such round is a copy of the logic that it reaches. If they do so in a
// loop, as a counter that clears itself does, the number of rounds is
// fixed and one more property, Prop.Settles, says that they are enough.
//
// # Unknown values
//
// Every x is a free input: one for each unknown bit of a constant or
// undriven net and step, and one for each operator that has no result,
// such as a division by zero (Q1). A state bit without a power-up value
// is free in the first step, and so is one whose value is only declared
// (Q3), unless Options.KeepInit is set (see also FreeLatches and
// FreeImplied). A memory without a write port is
// a constant whatever Options say. So for every run of the evaluator
// there is one of the system with the same value wherever the evaluator
// has a 0 or 1; the tests check it, and that what is x there takes both
// values here.
//
// Inputs and free first values are values of their VHDL type: a range or
// an enumeration that does not fill its bits has codes that nobody can
// give.
//
// An inout port is an input: the world outside may drive it to anything
// (Q2). Two drivers inside the design that differ are a property.
//
// # Resets
//
// The inputs that reset registers are found and are active in the first
// step, or, in the Instant encoding, until every clock had an edge.
// Assertions and covers do not count before that, and the registers of
// monitors (rtl.AttrMonitor) keep their power-up value: they begin when
// the reset ends, and so do assumptions with a clock. A register has its
// reset value only if this sequence brings it there. Afterwards the
// resets are free inputs, or with ResetOnce over at some later time. A
// reset that an assumption reads is left to that assumption.
package model

package server

import (
	"strconv"
	"strings"
)

// Condition words when the transition is taken: "" for always.
func (e Transition) Condition() string {
	var alts []string
	for _, w := range e.When {
		if len(w) == 0 {
			return ""
		}
		alts = append(alts, strings.Join(w, " and "))
	}
	return strings.Join(alts, " or ")
}

// Mermaid draws the machine as a Mermaid state diagram.
func (m StateMachine) Mermaid() string {
	var b strings.Builder
	b.WriteString("stateDiagram-v2\n")
	for i, s := range m.States {
		b.WriteString("  state \"" + entities(s.Name) + "\" as s" +
			strconv.Itoa(i) + "\n")
	}
	if m.Reset >= 0 {
		b.WriteString("  [*] --> s" + strconv.Itoa(m.Reset) + "\n")
	}
	for _, e := range m.Transitions {
		b.WriteString("  s" + strconv.Itoa(e.From) + " --> s" +
			strconv.Itoa(e.To))
		if c := e.Condition(); c != "" {
			b.WriteString(" : " + entities(c))
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// entities writes the characters that Mermaid gives a meaning as its
// entity codes.
func entities(s string) string {
	return strings.NewReplacer("#", "#35;", ";", "#59;", ":", "#58;",
		`"`, "#quot;", "\n", " ").Replace(s)
}

// Graphviz draws the machine in the DOT language.
func (m StateMachine) Graphviz() string {
	var b strings.Builder
	b.WriteString("digraph " + quoted(m.Name) + " {\n")
	for i, s := range m.States {
		b.WriteString("  s" + strconv.Itoa(i) + " [label=" +
			quoted(s.Name))
		switch {
		case s.Unreachable:
			b.WriteString(", style=dashed")
		case s.DeadEnd:
			b.WriteString(", peripheries=2")
		}
		b.WriteString("];\n")
	}
	if m.Reset >= 0 {
		b.WriteString("  reset [shape=point];\n  reset -> s" +
			strconv.Itoa(m.Reset) + ";\n")
	}
	for _, e := range m.Transitions {
		b.WriteString("  s" + strconv.Itoa(e.From) + " -> s" +
			strconv.Itoa(e.To))
		if c := e.Condition(); c != "" {
			b.WriteString(" [label=" + quoted(c) + "]")
		}
		b.WriteString(";\n")
	}
	b.WriteString("}\n")
	return b.String()
}

func quoted(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n",
		" ").Replace(s) + `"`
}

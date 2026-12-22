package elab

import (
	"bytes"
	"reflect"
	"slices"
	"testing"
)

// TestStateFields fails when a type whose values Clone copies gets a
// field that is neither written by AppendState nor known to be no
// state of the run: then a checkpoint or its encoding may miss it
// (#74).
func TestStateFields(t *testing.T) {
	for _, c := range []struct {
		of             any
		written, known []string
	}{
		// ctx, b and at are set by every resume; elab only while
		// newShared runs; idx, prog and ev are the design's.
		{machine{}, []string{"w", "frames", "started", "dead", "wait",
			"sync", "lastRet", "lastReturned"}, []string{"prog", "idx",
			"ev", "ctx", "b", "at", "elab"}},
		{suspended{}, []string{"parts", "cond"}, []string{"ev"}},
		// call is the call statement of the frame below, whose cursor
		// is written.
		{frame{}, []string{"sub", "vars", "obj", "conts", "fn", "ret",
			"returned", "outs"}, []string{"call"}},
		{slot{}, []string{"v", "t", "sig"}, nil},
		{outArg{}, []string{"formal", "dst"}, nil},
		{place{}, []string{"kind", "frame", "obj", "in", "d", "path",
			"alias"}, nil},
		{step{}, []string{"slice", "off", "n", "r"}, nil},
		{cont{}, []string{"ss", "i", "loop", "r", "k"}, nil},
		// d, o and prog are the design's; order, prot and rtConst are
		// caches of it; copy and copied are a Clone pass's.
		{world{}, []string{"shared", "eager", "heap", "objs", "files",
			"disk", "next", "mirrors", "gc", "cwd"}, []string{"d", "o",
			"prog", "order", "prot", "rtConst", "copy", "copied"}},
		// machines, nreg and want are the same in every copy.
		{gcState{}, []string{"since", "last", "peak", "collections",
			"reported"}, []string{"machines", "nreg", "want", "holds"}},
		{protObj{}, []string{"vars"}, []string{"typ"}},
		{fileState{}, []string{"name", "open", "mode", "std", "data",
			"pos"}, nil},
		{mirrorState{}, []string{"objs", "faces", "links"}, nil},
		// st is the declared subtype et is the layout of.
		{mnode{}, []string{"sub", "class", "et", "v", "deref", "fname",
			"fmode"}, []string{"st"}},
	} {
		ty := reflect.TypeOf(c.of)
		for f := range ty.Fields() {
			if !slices.Contains(c.written, f.Name) &&
				!slices.Contains(c.known, f.Name) {
				t.Errorf("%s.%s: write it in AppendState and copy it "+
					"in clone, or say here why it is no state",
					ty.Name(), f.Name)
			}
		}
		if n := len(c.written) + len(c.known); n != ty.NumField() {
			t.Errorf("%s has %d fields, %d are listed", ty.Name(),
				ty.NumField(), n)
		}
	}
}

// TestCloneForgetsWorld: a clone and what it was cloned from hold
// neither each other's world nor any older one, so a checkpoint the
// debugger drops can be collected. A chain of clones of clones used to
// keep them all alive.
func TestCloneForgetsWorld(t *testing.T) {
	r := simWorld(t, twoInstances, "tb", "2008", 0)
	n := len(r.d.Model.Processes)
	k := r.k
	for range 3 {
		c := k.Clone()
		a, b := worldOf(k, n), worldOf(c, n)
		if a == nil || b == nil || a == b {
			t.Fatal("the clone has no world of its own")
		}
		if a.copy != nil || b.copy != nil {
			t.Fatal("a world holds the copy made of it")
		}
		for _, m := range b.gc.machines {
			if m != nil && (m.w != b || m.at.m != nil) {
				t.Fatal("a cloned process holds the old one")
			}
		}
		if !bytes.Equal(c.AppendState(nil), k.AppendState(nil)) ||
			c.CloneSize() != k.CloneSize() {
			t.Fatal("the clone's state differs")
		}
		k = c
	}
}

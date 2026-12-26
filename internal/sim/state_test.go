package sim

import (
	"reflect"
	"slices"
	"strconv"
	"testing"

	"github.com/connerohnesorge/gohard/v3/internal/diag"
	"github.com/connerohnesorge/gohard/v3/internal/eval"
)

// TestStateFields fails when a type Clone copies gets a field that is
// neither written by AppendState nor known to be no state of the run
// (#74).
func TestStateFields(t *testing.T) {
	for _, c := range []struct {
		of             any
		written, known []string
	}{
		// m and opts are the design's; site is only read while a
		// process runs; traceSigs are how the trace declares the
		// model's signals; split, up and drive are the nets of ports;
		// checked and checks index the model's range checks; ctx points
		// to k; seen is made from diags.
		{Kernel{}, []string{"now", "delta", "cyc", "stepNo", "seq",
			"run", "status", "inited", "err", "nets", "drivers", "sigs",
			"procs", "queue", "compactAt", "forces", "forced", "post",
			"multi", "stopReq", "stopCode", "current", "budget", "diags",
			"asserts", "assertOff", "formats", "readSev", "psl"},
			[]string{"m", "opts", "site", "traceSigs", "split", "up",
				"drive", "checked", "checks", "ctx", "seen"}},
		{net{}, []string{"cur", "last", "lastEvent", "lastActive",
			"eventCyc", "activeCyc", "actProc", "forced", "drivers",
			"waiters", "compactAt"}, []string{"resolve", "users"}},
		// Sites are the debugger's own: a run without it has none.
		{netForce{}, []string{"forced", "force", "oforced", "oforce",
			"init", "at", "over", "deposit"}, []string{"proc", "site"}},
		{waiter{}, []string{"proc", "gen"}, nil},
		{driver{}, []string{"proc", "net", "cur", "null", "wave"},
			[]string{"site"}},
		{txn{}, []string{"at", "v", "null"}, []string{"site"}},
		// cache is the value the nets give; nets and traces are the
		// model's.
		{sigState{}, []string{"eventCyc", "activeCyc", "stepNo",
			"stepStart", "stepEvents", "glitched"}, []string{"nets",
			"cache", "cacheOK", "traces"}},
		{procState{}, []string{"code", "gen", "waiting", "done", "wait",
			"readyCyc", "postReady", "lastRun"}, nil},
		{Wait{}, []string{"On", "Until", "HasFor", "For"}, nil},
		{qitem{}, []string{"at", "seq", "drv", "proc", "gen"}, nil},
		{forceOp{}, []string{"net", "release", "out", "v"},
			[]string{"proc", "site"}},
		{pslState{}, []string{"epoch", "failed", "coverAssert", "covers",
			"asserts"}, nil},
	} {
		ty := reflect.TypeOf(c.of)
		for f := range ty.Fields() {
			if !slices.Contains(c.written, f.Name) &&
				!slices.Contains(c.known, f.Name) {
				t.Errorf("%s.%s: write it in AppendState and copy it "+
					"in Clone, or say here why it is no state",
					ty.Name(), f.Name)
			}
		}
		if n := len(c.written) + len(c.known); n != ty.NumField() {
			t.Errorf("%s has %d fields, %d are listed", ty.Name(),
				ty.NumField(), n)
		}
	}
}

// TestSizes: the sizes CloneSize counts with are the real ones on a
// 64-bit machine, so the checkpoint budget (debug.checkpoint_bytes)
// means bytes.
func TestSizes(t *testing.T) {
	if strconv.IntSize != 64 {
		t.Skip("not a 64-bit machine")
	}
	for _, c := range []struct {
		name string
		real uintptr
		size int64
	}{
		{"net", reflect.TypeFor[net]().Size(), sizeNet},
		{"driver", reflect.TypeFor[driver]().Size(), sizeDriver},
		{"txn", reflect.TypeFor[txn]().Size(), sizeTxn},
		{"waiter", reflect.TypeFor[waiter]().Size(), sizeWaiter},
		{"sigState", reflect.TypeFor[sigState]().Size(), sizeSig},
		{"procState", reflect.TypeFor[procState]().Size(), sizeProc},
		{"qitem", reflect.TypeFor[qitem]().Size(), sizeItem},
		{"netForce", reflect.TypeFor[netForce]().Size(), sizeForce},
		{"forceOp", reflect.TypeFor[forceOp]().Size(), sizeForceOp},
		{"Diagnostic", reflect.TypeFor[diag.Diagnostic]().Size(), sizeDiag},
		{"traceSig", reflect.TypeFor[traceSig]().Size(), sizeTrace},
		{"Value", reflect.TypeFor[eval.Value]().Size(), SizeValue},
	} {
		if int64(c.real) != c.size {
			t.Errorf("a %s has %d bytes, CloneSize counts %d", c.name,
				c.real, c.size)
		}
	}
}

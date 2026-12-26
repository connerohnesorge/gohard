package sim

import (
	"slices"

	"github.com/connerohnesorge/gohard/v3/internal/eval"
	"github.com/connerohnesorge/gohard/v3/internal/trace"
)

// sources.go gives each net the sources of its signal (LRM 6.4.2.3): the
// drivers of processes, and the ports of mode out, inout and buffer that
// are associated with it. Such a port has a driving value of its own
// (LRM 14.7.3.2), its default when it has no source. A port shares the
// net of its actual when their values cannot differ, as they cannot in
// nearly every design, so this costs nothing during the run. The other
// ports get a net of their own, the value of which is a driver of the
// net of the actual (Kernel.up).

// Associative is implemented by a Resolver that returns the value of a
// single driver as it is, and for which it makes no difference whether
// some of the drivers are resolved first.
type Associative interface {
	Resolver
	Associative() bool
}

func associative(r Resolver) bool {
	if r == nil {
		return true
	}
	a, ok := r.(Associative)
	return ok && a.Associative()
}

// constSource is the driver of net, for a port without a source or, if
// child is not 0, for the net child-1 of a port.
type constSource struct {
	net, child int32
	v          eval.Value
}

// driveDir reports whether a port of mode d is a source of its actual.
func driveDir(d trace.Dir) bool {
	return d == trace.Out || d == trace.Inout || d == trace.Buffer
}

// leafDir is the mode of leaf j of s.
func (s *Signal) leafDir(j int) trace.Dir {
	if j < len(s.LeafDirs) {
		return s.LeafDirs[j]
	}
	return s.Dir
}

// leafResolve is the resolution function of leaf j of s.
func (s *Signal) leafResolve(j int) Resolver {
	if s.LeafResolve != nil {
		if j < len(s.LeafResolve) {
			return s.LeafResolve[j]
		}
		return nil
	}
	return s.Resolve
}

// isSource reports whether s is a port that is a source of its actual.
func (s *Signal) isSource() bool {
	return s.Collapsed && (driveDir(s.Dir) ||
		slices.ContainsFunc(s.LeafDirs, driveDir))
}

// splitter splits the nets of buildNets.
type splitter struct {
	k *Kernel
	// base is the index of the first leaf of each signal; the other
	// slices have an element for each leaf of each signal.
	base []int32
	// count is the number of sources; alone says that the net that
	// holds the driving value has no source but those of the leaf.
	count  []int32
	alone  []bool
	consts []constSource
}

// splitNets gives the ports that need it nets of their own, and returns the
// drivers that the ports are. order is that of buildNets.
func (k *Kernel) splitNets(order []int32) []constSource {
	ss := k.m.Signals
	if !slices.ContainsFunc(order, func(i int32) bool {
		return ss[i].isSource()
	}) {
		return nil
	}
	sp := splitter{k: k, base: make([]int32, len(ss)+1)}
	for i := range ss {
		sp.base[i+1] = sp.base[i] + int32(len(k.sigs[i].nets))
	}
	n := sp.base[len(ss)]
	sp.count, sp.alone = make([]int32, n), make([]bool, n)
	sp.countSources(order)
	for i := range sp.alone {
		sp.alone[i] = true
	}
	for _, i := range order {
		sp.port(int(i))
	}
	return sp.consts
}

// actual calls f with each leaf j of the collapsed signal s and the leaf
// of the signal it is a part of.
func (sp *splitter) actual(s *Signal, f func(j int, sig SigID, leaf int)) {
	if s.Pieces == nil {
		for j := range leaves(s.Init) {
			f(j, s.Of, s.Offset+j)
		}
		return
	}
	j := 0
	for _, pc := range s.Pieces {
		n := pc.N
		if n < 0 {
			n = len(sp.k.sigs[pc.Sig].nets) - pc.First
		}
		for i := range n {
			f(j, pc.Sig, pc.First+i)
			j++
		}
	}
}

func (sp *splitter) countSources(order []int32) {
	k := sp.k
	last := make([]int32, len(sp.count))
	for pi := range k.m.Processes {
		for _, t := range k.m.Processes[pi].Drivers {
			lo, hi, err := k.span(t)
			if err != nil {
				continue // New reports it
			}
			b := int(sp.base[t.Sig])
			for x := b + lo; x < b+hi; x++ {
				if last[x] != int32(pi)+1 {
					last[x] = int32(pi) + 1
					sp.count[x]++
				}
			}
		}
	}
	// The ports inside come later in the order. What is no port, like
	// an alias, and a port of mode in pass on what they have.
	for _, i := range slices.Backward(order) {
		s := &k.m.Signals[i]
		b := sp.base[i]
		sp.actual(s, func(j int, sig SigID, leaf int) {
			x := sp.base[sig] + int32(leaf)
			if driveDir(s.leafDir(j)) {
				sp.count[x]++
			} else {
				sp.count[x] += sp.count[b+int32(j)]
			}
		})
	}
}

// port gives the collapsed signal i its nets.
func (sp *splitter) port(i int) {
	k := sp.k
	s := &k.m.Signals[i]
	st := &k.sigs[i]
	b := sp.base[i]
	// The nets, nil for those of buildNets.
	var read, drive []int32
	set := func(j int, r, d int32) {
		if read == nil && (r != st.nets[j] || d != r) {
			read = slices.Clone(st.nets)
		}
		if drive == nil && d != r {
			drive = slices.Clone(read)
		}
		if read != nil {
			read[j] = r
		}
		if drive != nil {
			drive[j] = d
		}
	}
	sp.actual(s, func(j int, sig SigID, leaf int) {
		up := sp.base[sig] + int32(leaf)
		x := b + int32(j)
		r, d := k.sigs[sig].nets[leaf], k.driveNets(sig)[leaf]
		dir := s.leafDir(j)
		if !driveDir(dir) {
			sp.alone[x] = sp.alone[up]
			set(j, r, d)
			return
		}
		res := s.leafResolve(j)
		n := &k.nets[d]
		switch {
		case sp.alone[up] && sp.count[up] == 1 && associative(n.resolve):
			// The only source: both have its value.
			if res != nil {
				n.resolve = res
			}
			if sp.count[x] == 0 {
				v, _ := leafAt(s.Init, j)
				n.cur, n.last = v, v
			}
			if dir != trace.Inout {
				r = d
			}
		case sp.count[up] > 1 && n.resolve == nil:
			// Several sources of an unresolved signal: an error, which
			// elaboration reports.
			sp.alone[x] = false
		case dir == trace.Inout && associative(n.resolve) &&
			associative(res):
			// The port reads the value of its actual, which is that of
			// all sources.
			sp.alone[x] = false
			if sp.count[x] == 0 {
				v, _ := leafAt(s.Init, j)
				sp.consts = append(sp.consts, constSource{net: d, v: v})
			}
		default:
			v, _ := leafAt(s.Init, j)
			own := int32(len(k.nets))
			if len(k.up) == 0 {
				k.split = own
			}
			k.nets = append(k.nets, net{cur: v, last: v, lastEvent: -1,
				lastActive: -1, actProc: -1, resolve: res})
			k.up = append(k.up, -1)
			sp.consts = append(sp.consts, constSource{net: d,
				child: own + 1, v: v})
			d = own
			if dir != trace.Inout {
				r = own
			}
		}
		set(j, r, d)
	})
	if read != nil {
		st.nets = read
	}
	if drive != nil {
		if k.drive == nil {
			k.drive = make([][]int32, len(k.sigs))
		}
		k.drive[i] = drive
	}
}

// driveNets returns the nets that the drivers of signal s are on.
func (k *Kernel) driveNets(s SigID) []int32 {
	if len(k.drive) > 0 && k.drive[s] != nil {
		return k.drive[s]
	}
	return k.sigs[s].nets
}

// addConsts adds the drivers that splitNets asked for.
func (k *Kernel) addConsts(consts []constSource) {
	for _, c := range consts {
		id := k.addDriver(-1, c.net, c.v)
		if c.child != 0 {
			k.up[c.child-1-k.split] = id
		}
	}
}

// lift computes the nets of ports among the touched nets of this cycle,
// the inner ones first, and touches the nets of their actuals with the
// result. It returns the other touched nets; done says that the run has
// ended.
func (k *Kernel) lift(touched []int32, changed *[]int32) (rest []int32,
	done bool,
) {
	// A port has a higher number than the nets around it.
	cut, _ := slices.BinarySearch(touched, k.split)
	ports := touched[cut:]
	var around []int32   // the nets that ports touch, not ports themselves
	var nested portQueue // the ports that ports touch
	for len(ports) > 0 || len(nested) > 0 {
		var ni int32
		if n := len(ports); len(nested) == 0 || n > 0 &&
			ports[n-1] > nested[0] {
			ni, ports = ports[n-1], ports[:n-1]
		} else {
			ni = nested.pop()
		}
		if k.updateNet(ni, changed) {
			return nil, true
		}
		id := k.up[ni-k.split]
		d := &k.drivers[id]
		n := &k.nets[ni]
		v, err := k.drivingValue(n)
		if err != nil {
			k.runtime(-1, err)
			return nil, true
		}
		out := &k.nets[d.net]
		if out.activeCyc != k.cyc {
			out.activeCyc = k.cyc
			out.actProc = -1
			for _, x := range out.drivers { // of an earlier cycle
				k.drivers[x].proc = max(k.drivers[x].proc, -1)
			}
			if d.net < k.split {
				around = append(around, d.net)
			} else {
				nested.push(d.net)
			}
		}
		if o := k.override(out); o != nil && n.actProc >= 0 &&
			k.forced[out.forced-1].deposit {
			o.null, o.wave = true, nil // as in cycle
		}
		d.cur, d.proc = v, liftedProc(n.actProc)
		if j := k.findSite(n); j >= 0 {
			d.site = k.drivers[j].site
		}
		if n.actProc >= 0 && (out.actProc < 0 || n.actProc < out.actProc) {
			out.actProc = n.actProc
		}
	}
	rest = touched[:cut]
	if len(around) > 0 {
		rest = append(rest, around...)
		slices.Sort(rest)
	}
	return rest, false
}

// portQueue is a binary heap with the highest net first.
type portQueue []int32

func (q *portQueue) push(ni int32) {
	h := append(*q, ni)
	*q = h
	for i := len(h) - 1; i > 0; {
		p := (i - 1) / 2
		if h[p] >= h[i] {
			return
		}
		h[p], h[i] = h[i], h[p]
		i = p
	}
}

// pop removes the highest net of a queue that is not empty.
func (q *portQueue) pop() int32 {
	h := *q
	top, n := h[0], len(h)-1
	h[0] = h[n]
	h = h[:n]
	*q = h
	for i := 0; ; {
		c := 2*i + 1
		if c+1 < n && h[c+1] > h[c] {
			c++
		}
		if c >= n || h[i] >= h[c] {
			return top
		}
		h[i], h[c] = h[c], h[i]
		i = c
	}
}

// liftedProc is driver.proc of the driver that a port is: the process
// whose value it has cannot be taken for a driver of its own.
func liftedProc(p int32) int32 {
	if p < 0 {
		return -1
	}
	return -2 - p
}

// findSite returns the driver of the process n.actProc on n, or the one
// a port has from it; -1 if there is none.
func (k *Kernel) findSite(n *net) int32 {
	if n.actProc < 0 {
		return -1
	}
	for _, d := range n.drivers {
		if p := k.drivers[d].proc; p == n.actProc ||
			p == liftedProc(n.actProc) {
			return d
		}
	}
	return -1
}

// drivingValue is the value of n for its actual, which a force of mode
// in does not change.
func (k *Kernel) drivingValue(n *net) (eval.Value, error) {
	if n.forced == 0 || !k.forced[n.forced-1].forced {
		return n.cur, nil
	}
	nf := &k.forced[n.forced-1]
	switch {
	case nf.oforced:
		return nf.oforce, nil
	case nf.over > 0 && !k.drivers[nf.over-1].null:
		return k.drivers[nf.over-1].cur, nil
	case len(n.drivers) == 0:
		return nf.init, nil
	case n.resolve != nil:
		return k.resolveNet(n)
	}
	return k.drivers[n.drivers[0]].cur, nil
}

// initNets computes the initial values of the nets (LRM 14.7.5.2). It
// runs the processes that convert a port or its actual, as the value
// that a conversion passes on is there from the start.
func (k *Kernel) initNets() {
	ic := &initState{k: k}
	for i := range k.procs {
		if k.m.Processes[i].Converts != nil {
			if ic.done == nil {
				ic.done = make([]bool, len(k.nets))
				ic.ran = make([]bool, len(k.procs))
			}
			if ic.convert(int32(i)); k.status.Done() {
				return
			}
		}
	}
	n := len(k.nets)
	if k.split > 0 {
		for ; n > int(k.split); n-- { // the inner ports first
			if ic.net(int32(n - 1)); k.status.Done() {
				return
			}
		}
	}
	for i := range n {
		if ic.net(int32(i)); k.status.Done() {
			return
		}
	}
}

// initState is what initNets has done; done and ran are nil in a design
// without conversions.
type initState struct {
	k     *Kernel
	cache initCache
	done  []bool // by net
	ran   []bool // by process
	child map[int32]int32
	// prefix has the net of S for each of S'DELAYED.
	prefix map[int32]int32
}

// net gives the net ni its initial value.
func (s *initState) net(ni int32) {
	k := s.k
	n := &k.nets[ni]
	if s.done != nil {
		if s.done[ni] {
			return
		}
		s.done[ni] = true
		if p, ok := s.prefixOf(ni); ok {
			if s.net(p); k.status.Done() {
				return
			}
			k.drivers[n.drivers[0]].cur = k.nets[p].cur
		}
		for _, d := range n.drivers {
			if p := k.drivers[d].proc; p >= 0 {
				if k.m.Processes[p].Converts != nil {
					s.convert(p)
				}
			} else if c, ok := s.childOf(d); ok {
				s.net(c)
			}
			if k.status.Done() {
				return
			}
		}
	}
	if len(n.drivers) > 0 {
		v := k.drivers[n.drivers[0]].cur
		if n.resolve != nil {
			var err error
			if v, err = s.cache.resolve(k, n); err != nil {
				k.runtime(-1, err)
				return
			}
		}
		n.cur, n.last = v, v
	}
	if o := k.override(n); o != nil {
		n.cur, n.last = o.cur, o.cur // conversions see it as well
	}
	if k.split > 0 && ni >= k.split {
		k.drivers[k.up[ni-k.split]].cur = n.cur
	}
}

// prefixOf returns the net of S if ni is one of S'DELAYED.
func (s *initState) prefixOf(ni int32) (int32, bool) {
	if s.prefix == nil {
		s.prefix = map[int32]int32{}
		for i := range s.k.m.Signals {
			x := &s.k.m.Signals[i]
			if x.Implicit != ImplicitDelayed {
				continue
			}
			for j, d := range s.k.sigs[i].nets {
				s.prefix[d] = s.k.sigs[x.Prefix].nets[j]
			}
		}
	}
	p, ok := s.prefix[ni]
	return p, ok
}

// childOf returns the net whose value the driver d is, if there is one.
func (s *initState) childOf(d int32) (int32, bool) {
	if s.child == nil {
		s.child = map[int32]int32{}
		for i, x := range s.k.up {
			s.child[x] = s.k.split + int32(i)
		}
	}
	c, ok := s.child[d]
	return c, ok
}

// convert runs the process p, which converts the value of a port or of
// its actual, once the value is known. What it assigns is the initial
// value of its driver.
func (s *initState) convert(p int32) {
	if s.ran[p] {
		return
	}
	s.ran[p] = true
	k := s.k
	for _, sig := range k.m.Processes[p].Converts {
		for _, ni := range k.sigs[sig].nets {
			if s.net(ni); k.status.Done() {
				return
			}
		}
	}
	if k.resume(p); k.status.Done() {
		return
	}
	for _, t := range k.m.Processes[p].Drivers {
		lo, hi, err := k.span(t)
		if err != nil {
			continue // New reported it
		}
		for j := lo; j < hi; j++ {
			if id, ok := k.findDriver(p, t.Sig, j); ok {
				if d := &k.drivers[id]; len(d.wave) > 0 {
					// The entry in the queue is stale now.
					d.cur, d.site, d.wave = d.wave[0].v, d.wave[0].site, nil
				}
			}
		}
	}
}

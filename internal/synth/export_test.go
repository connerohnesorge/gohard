package synth

// Plain returns options that leave out state machines, multiply-adds
// and the other shapes, to compare designs with and without them.
func Plain(o Options) Options {
	o.plain = true
	return o
}

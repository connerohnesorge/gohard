package techmap

// Eager returns options that use blocks, carry chains, enables and
// resets wherever they can be used, to test them on small designs.
func Eager(o Options) Options {
	o.tune = tune{chain: 1, enables: 1, resets: 1}
	return o
}

// Folded returns options that give no register a clock enable, but for
// those whose reset needs it too.
func Folded(o Options) Options {
	o.tune = usualTune
	o.tune.fold = true
	return o
}

// Enabled returns options that keep every clock enable, however late.
func Enabled(o Options) Options {
	o.tune = usualTune
	o.tune.keep = true
	return o
}

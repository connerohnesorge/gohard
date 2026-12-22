package techmap

// Eager returns options that use blocks, carry chains, enables and
// resets wherever they can be used, to test them on small designs.
func Eager(o Options) Options {
	o.tune = tune{chain: 1, enables: 1, resets: 1}
	return o
}

package sat

// varHeap is a binary heap of variables, highest activity first and
// the lower index first among equals, so its order is fixed.
type varHeap struct {
	heap []int32
	pos  []int32 // by variable: index in heap, or -1
}

func (h *varHeap) grow(n int) {
	for len(h.pos) < n {
		h.pos = append(h.pos, -1)
	}
}

func (h *varHeap) has(v int) bool { return h.pos[v] >= 0 }

func (h *varHeap) push(v int, act []float64) {
	if h.has(v) {
		return
	}
	h.pos[v] = int32(len(h.heap))
	h.heap = append(h.heap, int32(v))
	h.up(len(h.heap)-1, act)
}

func less(a, b int32, act []float64) bool {
	x, y := act[a], act[b]
	return x > y || x == y && a < b
}

func (h *varHeap) up(i int, act []float64) {
	v := h.heap[i]
	for i > 0 {
		p := (i - 1) / 2
		if !less(v, h.heap[p], act) {
			break
		}
		h.heap[i] = h.heap[p]
		h.pos[h.heap[i]] = int32(i)
		i = p
	}
	h.heap[i] = v
	h.pos[v] = int32(i)
}

func (h *varHeap) down(i int, act []float64) {
	v := h.heap[i]
	for {
		c := 2*i + 1
		if c >= len(h.heap) {
			break
		}
		if c+1 < len(h.heap) && less(h.heap[c+1], h.heap[c], act) {
			c++
		}
		if !less(h.heap[c], v, act) {
			break
		}
		h.heap[i] = h.heap[c]
		h.pos[h.heap[i]] = int32(i)
		i = c
	}
	h.heap[i] = v
	h.pos[v] = int32(i)
}

func (h *varHeap) pop(act []float64) (int, bool) {
	if len(h.heap) == 0 {
		return 0, false
	}
	v := h.heap[0]
	last := h.heap[len(h.heap)-1]
	h.heap = h.heap[:len(h.heap)-1]
	h.pos[v] = -1
	if len(h.heap) > 0 {
		h.heap[0] = last
		h.pos[last] = 0
		h.down(0, act)
	}
	return int(v), true
}

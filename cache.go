package udf

import "sync"

// entryWeight is the approximate memory a cached entry keeps (design 9):
// a fixed share for the entry and its cache slot, the capacity of its
// extent map and its embedded data.
func entryWeight(e *entry) int64 {
	return entryBaseWeight + int64(cap(e.ext))*extentWeight + int64(cap(e.embedded))
}

// directoryWeight is the approximate memory a cached directory keeps
// (design 9): a fixed share for the directory and its cache slot, the
// capacity of its entry slice, each name, each name index slot with the
// bytes of a key that is no listed name (a decoded identifier), and the
// entry of the directory, which may hold a large extent map.
func directoryWeight(d *directory) int64 {
	w := dirBaseWeight + int64(cap(d.entries))*direntWeight + int64(len(d.byName))*nameIndexWeight
	for _, de := range d.entries {
		w += int64(len(de.name))
	}
	for k, i := range d.byName {
		if i < 0 || i >= len(d.entries) || d.entries[i].name != k {
			w += int64(len(k))
		}
	}
	if d.entry != nil {
		w += entryWeight(d.entry)
	}
	return w
}

// lru is a bounded least recently used cache, safe for concurrent use
// (design 10.3). Values are immutable once added: a cache hands the same
// value to every caller, who must not change it.
//
// The values sit in a slice of at most limit nodes, linked from the most
// recently used (head) to the least (tail) by index, so that a hit
// neither allocates nor follows pointers out of the slice; a full cache
// reuses the node of its tail.
//
// A weighted cache (newWeightedLRU) also keeps the sum of the weights of
// its values within weightLimit, evicting from the tail; it never retains
// a value heavier than weightLimit. Its evicted nodes wait on a free list.
type lru[K comparable, V any] struct {
	mu            sync.Mutex
	limit         int
	weightLimit   int64
	weightOf      func(V) int64
	currentWeight int64
	m             map[K]int32 // node index of each key
	nodes         []lruNode[K, V]
	head, tail    int32 // -1 when empty
	free          int32 // head of unlinked reusable nodes, -1 when empty
}

// lruNode is one key and value of an lru and its neighbours, -1 for none.
type lruNode[K comparable, V any] struct {
	k          K
	v          V
	weight     int64
	prev, next int32
}

// newLRU returns an empty cache of at most capacity values, at least one
// and at most 2^31 - 1.
func newLRU[K comparable, V any](capacity int) *lru[K, V] {
	capacity = min(max(capacity, 1), 1<<31-1)
	return &lru[K, V]{limit: capacity, m: map[K]int32{}, head: -1, tail: -1, free: -1}
}

// newWeightedLRU returns an LRU bounded by both capacity and the sum of
// weightOf for its values. A value larger than weightLimit is not retained.
func newWeightedLRU[K comparable, V any](capacity int, weightLimit int64, weightOf func(V) int64) *lru[K, V] {
	c := newLRU[K, V](capacity)
	c.weightLimit, c.weightOf = max(weightLimit, 0), weightOf
	return c
}

// get returns the value of k and makes it the most recently used.
func (c *lru[K, V]) get(k K) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	i, ok := c.m[k]
	if !ok {
		var zero V
		return zero, false
	}
	c.toFront(i)
	return c.nodes[i].v, true
}

// add sets the value of k, the most recently used, evicting the least
// recently used value when the cache is full.
func (c *lru[K, V]) add(k K, v V) {
	w := int64(0)
	if c.weightOf != nil {
		w = c.weightOf(v)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.weightOf != nil {
		c.addWeighted(k, v, w)
		return
	}
	if i, ok := c.m[k]; ok {
		c.nodes[i].v = v
		c.toFront(i)
		return
	}
	c.insert(k, v, 0)
}

// getOrAdd returns the value of k, ok true, when there is one; otherwise
// it adds v and returns v, ok false. Either way k becomes the most
// recently used. Lookup and insertion are one step, so concurrent callers
// agree on the first value.
func (c *lru[K, V]) getOrAdd(k K, v V) (V, bool) {
	w := int64(0)
	if c.weightOf != nil {
		w = c.weightOf(v)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if i, ok := c.m[k]; ok {
		c.toFront(i)
		return c.nodes[i].v, true
	}
	if c.weightOf != nil {
		c.addWeighted(k, v, w)
	} else {
		c.insert(k, v, 0)
	}
	return v, false
}

// len returns the number of values held.
func (c *lru[K, V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// weight returns the total value weight, for tests and cache accounting.
func (c *lru[K, V]) weight() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.currentWeight
}

// addWeighted adds k and evicts least recently used values until both bounds
// hold. c.mu is held.
func (c *lru[K, V]) addWeighted(k K, v V, w int64) {
	if w < 0 || w > c.weightLimit {
		if i, ok := c.m[k]; ok {
			c.remove(i)
		}
		return
	}
	if i, ok := c.m[k]; ok {
		c.currentWeight += w - c.nodes[i].weight
		c.nodes[i].v, c.nodes[i].weight = v, w
		c.toFront(i)
		for c.currentWeight > c.weightLimit {
			c.evictTail()
		}
		return
	}
	for len(c.m) >= c.limit || w > c.weightLimit-c.currentWeight {
		c.evictTail()
	}
	c.insert(k, v, w)
}

// insert adds k, which is not held, at the front; when the cache is full
// the tail's node is reused. c.mu is held.
func (c *lru[K, V]) insert(k K, v V, w int64) {
	var i int32
	switch {
	case c.free >= 0:
		i = c.free
		c.free = c.nodes[i].next
	case len(c.nodes) < c.limit:
		i = int32(len(c.nodes)) // len(c.nodes) < c.limit <= 2^31 - 1
		c.nodes = append(c.nodes, lruNode[K, V]{prev: -1, next: -1})
	default:
		i = c.tail
		delete(c.m, c.nodes[i].k)
		c.currentWeight -= c.nodes[i].weight
		c.unlink(i)
	}
	c.nodes[i].k, c.nodes[i].v, c.nodes[i].weight = k, v, w
	c.m[k] = i
	c.currentWeight += w
	c.pushFront(i)
}

// evictTail removes the least recently used item and makes its node reusable.
// c.mu is held.
func (c *lru[K, V]) evictTail() {
	c.remove(c.tail)
}

// remove unlinks and releases node i. c.mu is held.
func (c *lru[K, V]) remove(i int32) {
	n := &c.nodes[i]
	delete(c.m, n.k)
	c.currentWeight -= n.weight
	c.unlink(i)
	var zeroK K
	var zeroV V
	n.k, n.v, n.weight = zeroK, zeroV, 0
	n.next, c.free = c.free, i
}

// toFront makes node i, which is linked, the head. c.mu is held.
func (c *lru[K, V]) toFront(i int32) {
	if c.head == i {
		return
	}
	c.unlink(i)
	c.pushFront(i)
}

// unlink takes node i out of the list. c.mu is held.
func (c *lru[K, V]) unlink(i int32) {
	n := &c.nodes[i]
	if n.prev >= 0 {
		c.nodes[n.prev].next = n.next
	} else {
		c.head = n.next
	}
	if n.next >= 0 {
		c.nodes[n.next].prev = n.prev
	} else {
		c.tail = n.prev
	}
	n.prev, n.next = -1, -1
}

// pushFront links the unlinked node i as the head. c.mu is held.
func (c *lru[K, V]) pushFront(i int32) {
	n := &c.nodes[i]
	n.prev, n.next = -1, c.head
	if c.head >= 0 {
		c.nodes[c.head].prev = i
	}
	c.head = i
	if c.tail < 0 {
		c.tail = i
	}
}

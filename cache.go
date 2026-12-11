package udf

import "sync"

// lru is a bounded least recently used cache, safe for concurrent use
// (design 10.3). Values are immutable once added: a cache hands the same
// value to every caller, who must not change it.
//
// The values sit in a slice of at most limit nodes, linked from the most
// recently used (head) to the least (tail) by index, so that a hit
// neither allocates nor follows pointers out of the slice; a full cache
// reuses the node of its tail.
type lru[K comparable, V any] struct {
	mu         sync.Mutex
	limit      int
	m          map[K]int32 // node index of each key
	nodes      []lruNode[K, V]
	head, tail int32 // -1 when empty
}

// lruNode is one key and value of an lru and its neighbours, -1 for none.
type lruNode[K comparable, V any] struct {
	k          K
	v          V
	prev, next int32
}

// newLRU returns an empty cache of at most capacity values, at least one
// and at most 2^31 - 1.
func newLRU[K comparable, V any](capacity int) *lru[K, V] {
	capacity = min(max(capacity, 1), 1<<31-1)
	return &lru[K, V]{limit: capacity, m: map[K]int32{}, head: -1, tail: -1}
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
	c.mu.Lock()
	defer c.mu.Unlock()
	if i, ok := c.m[k]; ok {
		c.nodes[i].v = v
		c.toFront(i)
		return
	}
	c.insert(k, v)
}

// getOrAdd returns the value of k, ok true, when there is one; otherwise
// it adds v and returns v, ok false. Either way k becomes the most
// recently used. Lookup and insertion are one step, so concurrent callers
// agree on the first value.
func (c *lru[K, V]) getOrAdd(k K, v V) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i, ok := c.m[k]; ok {
		c.toFront(i)
		return c.nodes[i].v, true
	}
	c.insert(k, v)
	return v, false
}

// len returns the number of values held.
func (c *lru[K, V]) len() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.m)
}

// insert adds k, which is not held, at the front; when the cache is full
// the tail's node is reused. c.mu is held.
func (c *lru[K, V]) insert(k K, v V) {
	var i int32
	if len(c.nodes) < c.limit {
		i = int32(len(c.nodes)) // len(c.nodes) < c.limit <= 2^31 - 1
		c.nodes = append(c.nodes, lruNode[K, V]{prev: -1, next: -1})
	} else {
		i = c.tail
		delete(c.m, c.nodes[i].k)
		c.unlink(i)
	}
	c.nodes[i].k, c.nodes[i].v = k, v
	c.m[k] = i
	c.pushFront(i)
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

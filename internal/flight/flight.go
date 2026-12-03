// Package flight collapses concurrent work on the same key into one call
// (request coalescing): when 500 visitors ask for a missing page at once,
// the origin sees one request.
package flight

import "sync"

type call[T any] struct {
	wg  sync.WaitGroup
	val T
	err error
}

type Group[T any] struct {
	mu sync.Mutex
	m  map[string]*call[T]
}

// Do runs fn once per key at a time. Callers that arrive while it runs wait
// and get the same result. leader is true for the caller that ran fn.
func (g *Group[T]) Do(key string, fn func() (T, error)) (v T, err error, leader bool) {
	g.mu.Lock()
	if g.m == nil {
		g.m = make(map[string]*call[T])
	}
	if c, ok := g.m[key]; ok {
		g.mu.Unlock()
		c.wg.Wait()
		return c.val, c.err, false
	}
	c := &call[T]{}
	c.wg.Add(1)
	g.m[key] = c
	g.mu.Unlock()

	defer func() {
		g.mu.Lock()
		delete(g.m, key)
		g.mu.Unlock()
		c.wg.Done()
	}()
	c.val, c.err = fn()
	return c.val, c.err, true
}

// InFlight reports whether work for key is running now.
func (g *Group[T]) InFlight(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	_, ok := g.m[key]
	return ok
}

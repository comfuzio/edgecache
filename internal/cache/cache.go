// Package cache is the RAM store: a sharded LRU bounded by bytes.
//
// Entries are immutable once stored (only their hit counter changes), so a
// stored entry can be served to many goroutines with no copying or locking.
package cache

import (
	"container/list"
	"hash/fnv"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const shardCount = 64

type Entry struct {
	Key string
	// Scheme, Host and PathQuery say how to fetch the entry again (refresh-ahead).
	// They are empty for entries that are not site pages (proxied assets).
	Scheme    string
	Host      string
	PathQuery string
	// Variant is the Cookie header (vary cookies only) the page was fetched
	// with, or "" for the default version.
	Variant string

	Status int
	Header http.Header
	Body   []byte
	Gzip   []byte // pre-compressed copy of Body, or nil
	ETag   string

	StoredAt   time.Time
	FreshUntil time.Time // served as HIT until here
	StaleUntil time.Time // served as STALE (and refreshed in background) until here
	ErrorUntil time.Time // served when the origin fails, until here

	hits atomic.Int64
	size int64
}

func (e *Entry) Hit()               { e.hits.Add(1) }
func (e *Entry) Hits() int64        { return e.hits.Load() }
func (e *Entry) Size() int64        { return e.size }
func (e *Entry) TTL() time.Duration { return e.FreshUntil.Sub(e.StoredAt) }

func computeSize(e *Entry) int64 {
	n := len(e.Body) + len(e.Gzip) + len(e.Key) + len(e.PathQuery) + len(e.Host) + len(e.Variant) + len(e.ETag) + 256
	for k, vs := range e.Header {
		n += len(k) + 16
		for _, v := range vs {
			n += len(v) + 16
		}
	}
	return int64(n)
}

type shard struct {
	mu    sync.Mutex
	items map[string]*list.Element
	lru   *list.List
}

type Cache struct {
	shards    [shardCount]shard
	max       int64
	used      atomic.Int64
	evictions atomic.Int64
	cursor    atomic.Uint32
}

func New(maxBytes int64) *Cache {
	c := &Cache{max: maxBytes}
	for i := range c.shards {
		c.shards[i].items = make(map[string]*list.Element)
		c.shards[i].lru = list.New()
	}
	return c
}

func (c *Cache) shardFor(key string) *shard {
	h := fnv.New32a()
	h.Write([]byte(key))
	return &c.shards[h.Sum32()%shardCount]
}

// Get returns the entry for key (fresh or not), or nil.
func (c *Cache) Get(key string) *Entry {
	s := c.shardFor(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		s.lru.MoveToFront(el)
		return el.Value.(*Entry)
	}
	return nil
}

// Set stores e, replacing any entry with the same key, and evicts old
// entries until the cache fits its budget. Entries over a quarter of the
// budget are refused.
func (c *Cache) Set(e *Entry) bool {
	e.size = computeSize(e)
	if e.size > c.max/4 {
		return false
	}
	s := c.shardFor(e.Key)
	s.mu.Lock()
	if el, ok := s.items[e.Key]; ok {
		old := el.Value.(*Entry)
		e.hits.Store(0)
		c.used.Add(-old.size)
		el.Value = e
		s.lru.MoveToFront(el)
	} else {
		s.items[e.Key] = s.lru.PushFront(e)
	}
	c.used.Add(e.size)
	s.mu.Unlock()
	c.evict()
	return true
}

// evict drops least-recently-used entries, one shard tail at a time in
// round-robin, until usage is within budget (an approximate global LRU that
// never holds more than one shard lock).
func (c *Cache) evict() {
	empty := 0
	for c.used.Load() > c.max && empty < shardCount {
		s := &c.shards[c.cursor.Add(1)%shardCount]
		s.mu.Lock()
		if el := s.lru.Back(); el != nil {
			e := s.lru.Remove(el).(*Entry)
			delete(s.items, e.Key)
			c.used.Add(-e.size)
			c.evictions.Add(1)
			empty = 0
		} else {
			empty++
		}
		s.mu.Unlock()
	}
}

func (c *Cache) Delete(key string) bool {
	s := c.shardFor(key)
	s.mu.Lock()
	defer s.mu.Unlock()
	if el, ok := s.items[key]; ok {
		e := s.lru.Remove(el).(*Entry)
		delete(s.items, key)
		c.used.Add(-e.size)
		return true
	}
	return false
}

// DeletePrefix removes every entry whose key starts with prefix ("" = all).
func (c *Cache) DeletePrefix(prefix string) int {
	n := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for k, el := range s.items {
			if strings.HasPrefix(k, prefix) {
				e := s.lru.Remove(el).(*Entry)
				delete(s.items, k)
				c.used.Add(-e.size)
				n++
			}
		}
		s.mu.Unlock()
	}
	return n
}

// DeleteFunc removes every entry for which match returns true.
func (c *Cache) DeleteFunc(match func(*Entry) bool) int {
	n := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		for k, el := range s.items {
			if e := el.Value.(*Entry); match(e) {
				s.lru.Remove(el)
				delete(s.items, k)
				c.used.Add(-e.size)
				n++
			}
		}
		s.mu.Unlock()
	}
	return n
}

// Range calls fn for a snapshot of all entries; fn runs without locks held.
func (c *Cache) Range(fn func(*Entry) bool) {
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		snap := make([]*Entry, 0, len(s.items))
		for _, el := range s.items {
			snap = append(snap, el.Value.(*Entry))
		}
		s.mu.Unlock()
		for _, e := range snap {
			if !fn(e) {
				return
			}
		}
	}
}

type Stats struct {
	Entries   int   `json:"entries"`
	UsedBytes int64 `json:"used_bytes"`
	MaxBytes  int64 `json:"max_bytes"`
	Evictions int64 `json:"evictions"`
}

func (c *Cache) Stats() Stats {
	n := 0
	for i := range c.shards {
		s := &c.shards[i]
		s.mu.Lock()
		n += len(s.items)
		s.mu.Unlock()
	}
	return Stats{Entries: n, UsedBytes: c.used.Load(), MaxBytes: c.max, Evictions: c.evictions.Load()}
}

package firewall

import (
	"net/netip"
	"sync"
	"time"
)

const limiterShards = 32

// limiter is a token bucket per client. IPv6 clients are grouped by /64,
// because one household or server usually owns a whole /64.
type limiter struct {
	rate   float64
	burst  float64
	shards [limiterShards]struct {
		mu sync.Mutex
		m  map[netip.Addr]*bucket
	}
}

type bucket struct {
	tokens float64
	last   time.Time
}

func newLimiter(rps float64, burst int) *limiter {
	l := &limiter{rate: rps, burst: float64(burst)}
	for i := range l.shards {
		l.shards[i].m = make(map[netip.Addr]*bucket)
	}
	return l
}

func limitKey(ip netip.Addr) netip.Addr {
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.Addr()
	}
	return ip
}

func (l *limiter) allow(ip netip.Addr, now time.Time) bool {
	k := limitKey(ip)
	b16 := k.As16()
	s := &l.shards[(uint(b16[15])^uint(b16[7]))%limiterShards]
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.m[k]
	if !ok {
		s.m[k] = &bucket{tokens: l.burst - 1, last: now}
		return true
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// prune forgets clients idle long enough to have a full bucket again.
func (l *limiter) prune(now time.Time) {
	idle := time.Duration(l.burst/l.rate*float64(time.Second)) + time.Minute
	for i := range l.shards {
		s := &l.shards[i]
		s.mu.Lock()
		for k, b := range s.m {
			if now.Sub(b.last) > idle {
				delete(s.m, k)
			}
		}
		s.mu.Unlock()
	}
}

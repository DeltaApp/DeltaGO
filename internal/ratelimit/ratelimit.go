// Package ratelimit is a small in-memory fixed-window rate limiter.
package ratelimit

import (
	"net/netip"
	"sync"
	"time"
)

type bucket struct {
	count int
	reset time.Time
}

// Limiter allows at most limit hits per key per window. A limit <= 0 rejects
// everything (the original uses 0 to switch a route off until it is enabled).
type Limiter struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu        sync.Mutex
	buckets   map[string]*bucket
	nextSweep time.Time
}

// New creates a limiter.
func New(limit int, window time.Duration) *Limiter {
	return &Limiter{
		limit:   limit,
		window:  window,
		now:     time.Now,
		buckets: make(map[string]*bucket),
	}
}

// Allow records a hit for key and reports whether it is within the limit.
func (l *Limiter) Allow(key string) bool {
	if l.limit <= 0 {
		return false
	}
	now := l.now()

	l.mu.Lock()
	defer l.mu.Unlock()

	if now.After(l.nextSweep) {
		for k, b := range l.buckets {
			if !now.Before(b.reset) {
				delete(l.buckets, k)
			}
		}
		l.nextSweep = now.Add(l.window)
	}

	b, ok := l.buckets[key]
	if !ok || !now.Before(b.reset) {
		l.buckets[key] = &bucket{count: 1, reset: now.Add(l.window)}
		return true
	}
	if b.count >= l.limit {
		return false
	}
	b.count++
	return true
}

// IPKey normalises an IP address for use as a limiter key. IPv6 addresses are
// grouped by /56 so one client can't dodge the limit by rotating addresses
// inside its prefix. Unparseable input is returned unchanged.
func IPKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is6() {
		return netip.PrefixFrom(addr, 56).Masked().String()
	}
	return addr.String()
}

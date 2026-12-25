// Package ratelimit admits HTTP requests under a per-IP fixed-window quota.
package ratelimit

import (
	"fmt"
	"net"
	"net/netip"
	"sync"
	"time"
)

type Decision struct {
	Allowed           bool
	RetryAfterSeconds int64
}

type Limiter struct {
	mu          sync.Mutex
	maxRequests int
	window      time.Duration
	now         func() time.Time
	windowStart time.Time
	counts      map[netip.Addr]int
}

// New anchors the first window at initialization. A nil clock uses time.Now.
func New(maxRequests int, window time.Duration, now func() time.Time) (*Limiter, error) {
	if maxRequests <= 0 || window <= 0 {
		return nil, fmt.Errorf("rate limit requires a positive request count and window duration")
	}
	if now == nil {
		now = time.Now
	}
	return &Limiter{
		maxRequests: maxRequests,
		window:      window,
		now:         now,
		windowStart: now(),
		counts:      make(map[netip.Addr]int),
	}, nil
}

// Allow counts one admitted request using only the actual TCP peer's IP.
func (l *Limiter) Allow(peer net.Addr) (Decision, error) {
	tcpPeer, ok := peer.(*net.TCPAddr)
	if !ok || tcpPeer == nil {
		return Decision{}, fmt.Errorf("rate limiter requires a TCP peer address")
	}
	ip, ok := netip.AddrFromSlice(tcpPeer.IP)
	if !ok {
		return Decision{}, fmt.Errorf("rate limiter requires a valid peer IP")
	}
	ip = ip.Unmap()

	l.mu.Lock()
	defer l.mu.Unlock()

	elapsed := max(l.now().Sub(l.windowStart), 0)
	if elapsed >= l.window {
		// Advance by whole windows so the start stays aligned to initialization.
		remainder := elapsed % l.window
		l.windowStart = l.windowStart.Add(elapsed - remainder)
		l.counts = make(map[netip.Addr]int)
		elapsed = remainder
	}

	count := l.counts[ip]
	if count >= l.maxRequests {
		remaining := l.window - elapsed
		seconds := int64(remaining / time.Second)
		if remaining%time.Second != 0 {
			seconds++
		}
		return Decision{RetryAfterSeconds: seconds}, nil
	}

	l.counts[ip] = count + 1
	return Decision{Allowed: true}, nil
}

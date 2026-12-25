package ratelimit

import (
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFixedWindowQuotaAndRetryAfter(t *testing.T) {
	start := time.Unix(1000, 0)
	now := start
	l := testLimiter(t, 3, time.Minute, func() time.Time { return now })

	for port := 9001; port <= 9003; port++ {
		checkDecision(t, l, testPeer("192.0.2.1", port), Decision{Allowed: true})
	}
	checkDecision(t, l, testPeer("192.0.2.1", 9004), Decision{RetryAfterSeconds: 60})

	now = start.Add(1500 * time.Millisecond)
	checkDecision(t, l, testPeer("192.0.2.1", 9005), Decision{RetryAfterSeconds: 59})

	now = start.Add(time.Minute - time.Nanosecond)
	checkDecision(t, l, testPeer("192.0.2.1", 9006), Decision{RetryAfterSeconds: 1})
	if got := l.counts[netip.MustParseAddr("192.0.2.1")]; got != 3 {
		t.Errorf("counter after rejected requests = %d, want 3", got)
	}

	now = start.Add(time.Minute)
	checkDecision(t, l, testPeer("192.0.2.1", 9007), Decision{Allowed: true})
}

func TestFixedWindowPeerIPNormalization(t *testing.T) {
	l := testLimiter(t, 1, time.Minute, func() time.Time { return time.Unix(1000, 0) })
	ipv4 := &net.TCPAddr{IP: net.IP{192, 0, 2, 1}, Port: 9001}
	checkDecision(t, l, ipv4, Decision{Allowed: true})
	checkDecision(t, l, testPeer("::ffff:192.0.2.1", 9002), Decision{RetryAfterSeconds: 60})
	checkDecision(t, l, testPeer("192.0.2.2", 9001), Decision{Allowed: true})

	checkDecision(t, l, testPeer("2001:db8::1", 9001), Decision{Allowed: true})
	checkDecision(t, l, testPeer("2001:0db8:0:0::1", 9002), Decision{RetryAfterSeconds: 60})
	checkDecision(t, l, testPeer("2001:db8::2", 9001), Decision{Allowed: true})
}

func TestFixedWindowCleanupRetainsOriginalAnchor(t *testing.T) {
	start := time.Unix(1000, 0)
	now := start
	l := testLimiter(t, 1, time.Minute, func() time.Time { return now })
	checkDecision(t, l, testPeer("192.0.2.1", 9001), Decision{Allowed: true})
	checkDecision(t, l, testPeer("192.0.2.2", 9001), Decision{Allowed: true})

	now = start.Add(3*time.Minute + 17*time.Second)
	current := testPeer("192.0.2.3", 9001)
	checkDecision(t, l, current, Decision{Allowed: true})
	if len(l.counts) != 1 || l.counts[netip.MustParseAddr("192.0.2.3")] != 1 {
		t.Errorf("expired peer counters were retained: %+v", l.counts)
	}
	checkDecision(t, l, current, Decision{RetryAfterSeconds: 43})

	now = start.Add(4 * time.Minute)
	checkDecision(t, l, current, Decision{Allowed: true})
}

func TestFixedWindowConcurrentQuota(t *testing.T) {
	const maxRequests = 37
	const total = 150
	l := testLimiter(t, maxRequests, time.Minute, func() time.Time { return time.Unix(1000, 0) })
	start := make(chan struct{})
	var clients sync.WaitGroup
	var admitted atomic.Int32
	clients.Add(total)
	for port := 9000; port < 9000+total; port++ {
		go func() {
			defer clients.Done()
			<-start
			decision, err := l.Allow(testPeer("192.0.2.1", port))
			if err != nil {
				t.Error(err)
			} else if decision.Allowed {
				admitted.Add(1)
			} else if decision.RetryAfterSeconds != 60 {
				t.Errorf("retry after = %d, want 60", decision.RetryAfterSeconds)
			}
		}()
	}
	close(start)
	clients.Wait()
	if got := admitted.Load(); got != maxRequests {
		t.Errorf("admitted %d requests, want %d", got, maxRequests)
	}
}

func TestFixedWindowRejectsInvalidSettingsAndPeers(t *testing.T) {
	if _, err := New(0, time.Minute, nil); err == nil {
		t.Error("zero count was accepted")
	}
	if _, err := New(1, -time.Second, nil); err == nil {
		t.Error("negative window was accepted")
	}

	l := testLimiter(t, 1, time.Minute, nil)
	for _, peer := range []net.Addr{nil, (*net.TCPAddr)(nil), &net.TCPAddr{}, &net.UnixAddr{Name: "other"}} {
		if decision, err := l.Allow(peer); err == nil || decision.Allowed {
			t.Errorf("Allow(%v) = %+v, %v; want invalid peer error", peer, decision, err)
		}
	}
	if len(l.counts) != 0 {
		t.Errorf("invalid peers changed limiter state: %+v", l.counts)
	}
}

func testPeer(ip string, port int) *net.TCPAddr {
	return &net.TCPAddr{IP: net.ParseIP(ip), Port: port}
}

func testLimiter(t *testing.T, maxRequests int, window time.Duration, now func() time.Time) *Limiter {
	t.Helper()
	l, err := New(maxRequests, window, now)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func checkDecision(t *testing.T, l *Limiter, peer net.Addr, want Decision) {
	t.Helper()
	got, err := l.Allow(peer)
	if err != nil || got != want {
		t.Fatalf("Allow(%v) = %+v, %v; want %+v", peer, got, err, want)
	}
}

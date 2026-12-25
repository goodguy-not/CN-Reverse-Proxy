package proxy

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
)

const balancedGET = "GET /balanced HTTP/1.1\r\nHost: alpha.test\r\n\r\n"

func TestReceiverBalancesRequestsAndSharesGroupAcrossRoutes(t *testing.T) {
	first := startLabelUpstream(t, "Frontend 1", new(atomic.Int32))
	second := startLabelUpstream(t, "Frontend 2", new(atomic.Int32))
	handler := mustHTTPHandler(t, balancedTestConfig(first, second), nil)
	addr, _, _ := startTestReceiver(t, handler.handle, ignoreTestConnection)

	for _, want := range []string{"Frontend 1", "Frontend 2", "Frontend 1", "Frontend 2"} {
		requireRoutedBody(t, addr, balancedGET, want)
	}
	requireRoutedBody(t, addr, "GET / HTTP/1.1\r\nHost: beta.test\r\n\r\n", "Frontend 2")
	requireRoutedBody(t, addr, balancedGET, "Frontend 1")
	requireRoutedBody(t, addr, "GET /also-balanced HTTP/1.1\r\nHost: alpha.test\r\n\r\n", "Frontend 2")
	requireRoutedBody(t, addr, balancedGET, "Frontend 1")
	requireRoutedBody(t, addr, "GET / HTTP/1.1\r\nHost: beta.test\r\n\r\n", "Frontend 2")
}

func TestReceiverQuotaRejectsBeforeDialOrRotationAndResets(t *testing.T) {
	var firstCalls, secondCalls atomic.Int32
	first := startLabelUpstream(t, "Frontend 1", &firstCalls)
	second := startLabelUpstream(t, "Frontend 2", &secondCalls)
	cfg := balancedTestConfig(first, second)
	cfg.RateLimit.MaxRequests = 3
	cfg.SSHUpstream = startRawUpstream(t, echoTestTCP)

	base := time.Unix(1000, 0)
	var offset atomic.Int64
	handler := mustHTTPHandler(t, cfg, func() time.Time {
		return base.Add(time.Duration(offset.Load()))
	})
	addr, tcpAddr, _ := startTestReceiver(t, handler.handle, newTCPForwarder(cfg, discardTestLog()).handle)

	tcpBefore := dialTestReceiver(t, tcpAddr)
	requireTCPEcho(t, tcpBefore, []byte("TCP before HTTP quota"))
	closeTestTCPWrite(t, tcpBefore)
	requireProxyBody(t, tcpBefore, nil)

	for _, want := range []string{"Frontend 1", "Frontend 2", "Frontend 1"} {
		requireRoutedBody(t, addr, balancedGET, want)
	}

	offset.Store(int64(1500 * time.Millisecond))
	// The body is deliberately unsent: the proxy must reject the request from
	// its headers, despite a spoofed IP and the large declared body.
	rejected := sendProxyRequest(t, addr, []byte("POST /balanced HTTP/1.1\r\nHost: alpha.test\r\n"+
		"X-Forwarded-For: 192.0.2.99\r\nForwarded: for=192.0.2.99\r\nContent-Length: 1000000000\r\n\r\n"))
	requireRateLimited(t, rejected, "59")
	if gotA, gotB := firstCalls.Load(), secondCalls.Load(); gotA != 2 || gotB != 1 {
		t.Errorf("upstream calls after rejection = %d and %d, want 2 and 1", gotA, gotB)
	}

	tcp := dialTestReceiver(t, tcpAddr)
	requireTCPEcho(t, tcp, []byte("TCP after HTTP quota"))
	closeTestTCPWrite(t, tcp)
	requireProxyBody(t, tcp, nil)

	offset.Store(int64(time.Minute))
	requireRoutedBody(t, addr, balancedGET, "Frontend 2")
	requireRoutedBody(t, addr, balancedGET, "Frontend 1")
	if gotA, gotB := firstCalls.Load(), secondCalls.Load(); gotA != 3 || gotB != 2 {
		t.Errorf("upstream calls after reset = %d and %d, want 3 and 2", gotA, gotB)
	}
}

func TestReceiverQuotaUsesTheTCPPeerAndSharesAcrossRoutes(t *testing.T) {
	var calls atomic.Int32
	upstream := startLabelUpstream(t, "ok", &calls)
	cfg := testHTTPConfig(upstream)
	cfg.RateLimit.MaxRequests = 1
	cfg.Routes = append(cfg.Routes, config.Route{Host: "alpha.test", PathPrefix: "/health", Upstream: "test"})
	handler := mustHTTPHandler(t, cfg, func() time.Time { return time.Unix(1000, 0) })
	addr, _, _ := startTestReceiver(t, handler.handle, ignoreTestConnection)

	requireRoutedBody(t, addr, routedGET, "ok")
	health := "GET /health HTTP/1.1\r\nHost: alpha.test\r\n"
	requireRateLimited(t, sendProxyRequest(t, addr, []byte(health+"\r\n")), "60")

	other := dialOtherLoopbackPeer(t, addr, handler)
	if _, err := io.WriteString(other, health+"X-Forwarded-For: 127.0.0.1\r\n\r\n"); err != nil {
		t.Fatal(err)
	}
	requireProxyBody(t, readProxyResponse(t, other, "GET", 200).Body, []byte("ok"))
	requireRateLimited(t, sendProxyRequest(t, addr, []byte(routedGET)), "60")
	if got := calls.Load(); got != 2 {
		t.Errorf("upstream calls = %d, want two admitted TCP peers", got)
	}
}

func TestReceiverQuotaCountsRoutingMissesButNotRejectedHeaders(t *testing.T) {
	var calls atomic.Int32
	upstream := startLabelUpstream(t, "ok", &calls)
	cfg := testHTTPConfig(upstream)
	cfg.RateLimit.MaxRequests = 2
	handler := mustHTTPHandler(t, cfg, func() time.Time { return time.Unix(1000, 0) })
	addr, _, _ := startTestReceiver(t, handler.handle, ignoreTestConnection)

	for _, tt := range []struct{ wire, want string }{
		{"GET / HTTP/1.1\r\n\r\n", "400 Bad Request"},
		{"GET / HTTP/1.1\r\nHost: alpha.test\r\nConnection: not a token\r\n\r\n", "400 Bad Request"},
		{"GET / HTTP/1.0\r\nHost: alpha.test\r\n\r\n", "505 HTTP Version Not Supported"},
		{"GET / HTTP/1.1\r\nHost: alpha.test\r\nExpect: 100-continue\r\n\r\n", "417 Expectation Failed"},
		{"GET / HTTP/1.1\r\nHost: unknown.test\r\n\r\n", "404 Not Found"},
	} {
		requireHTTPStatus(t, sendProxyRequest(t, addr, []byte(tt.wire)), tt.want)
	}
	requireRoutedBody(t, addr, routedGET, "ok")
	requireRateLimited(t, sendProxyRequest(t, addr, []byte(routedGET)), "60")
	if got := calls.Load(); got != 1 {
		t.Errorf("upstream calls = %d, want one routed request", got)
	}
}

func balancedTestConfig(first, second string) config.Config {
	cfg := testHTTPConfig(first, second)
	cfg.UpstreamGroups = map[string][]string{
		"balanced": {first, second},
		"single":   {second},
	}
	cfg.Routes = []config.Route{
		{Host: "alpha.test", PathPrefix: "/balanced", Upstream: "balanced"},
		{Host: "alpha.test", PathPrefix: "/also-balanced", Upstream: "balanced"},
		{Host: "beta.test", PathPrefix: "/", Upstream: "single"},
	}
	return cfg
}

func startLabelUpstream(t *testing.T, label string, calls *atomic.Int32) string {
	t.Helper()
	return startRawUpstream(t, func(conn net.Conn) error {
		calls.Add(1)
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		_, err := fmt.Fprintf(conn, "HTTP/1.1 200 OK\r\nContent-Length: %d\r\n\r\n%s", len(label), label)
		return err
	})
}

func requireRoutedBody(t *testing.T, addr, wire, want string) {
	t.Helper()
	client := sendProxyRequest(t, addr, []byte(wire))
	requireProxyBody(t, readProxyResponse(t, client, "GET", 200).Body, []byte(want))
}

func requireRateLimited(t *testing.T, client net.Conn, retry string) {
	t.Helper()
	reader := bufio.NewReader(client)
	response, err := httpmsg.ReadResponse(reader, "GET")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 429 || response.ReasonPhrase != "Too Many Requests" {
		t.Fatalf("status = %d %q, want 429 Too Many Requests", response.StatusCode, response.ReasonPhrase)
	}
	for name, want := range map[string]string{"Retry-After": retry, "Connection": "close", "Content-Length": "0"} {
		if values := response.Headers.Values(name); len(values) != 1 || values[0] != want {
			t.Errorf("%s = %q, want %q", name, values, want)
		}
	}
	requireProxyBody(t, response.Body, nil)
	requireProxyBody(t, reader, nil)
}

func dialOtherLoopbackPeer(t *testing.T, addr string, handler *httpHandler) net.Conn {
	t.Helper()
	dialer := net.Dialer{
		LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 2)},
		Timeout:   testTimeout,
	}
	client, err := dialer.Dial("tcp4", addr)
	if err == nil {
		t.Cleanup(func() { client.Close() })
		if err := client.SetDeadline(time.Now().Add(testTimeout)); err != nil {
			t.Fatal(err)
		}
		return client
	}

	// Some systems assign only 127.0.0.1 to IPv4 loopback; use IPv6 there.
	probe, ipv6Err := net.Listen("tcp6", "[::1]:0")
	if ipv6Err != nil {
		t.Skipf("no second loopback address: IPv4 %v; IPv6 %v", err, ipv6Err)
	}
	probe.Close()
	ipv6Addr, _, _ := startTestReceiverOn(t, "[::1]:0", handler.handle, ignoreTestConnection)
	return dialTestReceiver(t, ipv6Addr)
}

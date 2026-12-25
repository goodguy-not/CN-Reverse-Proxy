package proxy

import (
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/router"
)

func TestReceiverHTTPStatus(t *testing.T) {
	routes := testRouter()
	httpAddr, _, _ := startTestReceiver(t, func(conn net.Conn) {
		handleHTTP(conn, testTimeout, routes)
	}, handleTCP)

	const get = "GET / HTTP/1.1\r\n"
	const post = "POST /echo HTTP/1.1\r\nHost: alpha.test\r\n"
	tests := []struct {
		name      string
		wire      string
		halfClose bool
		want      string
	}{
		{name: "valid length", wire: post + "Content-Length: 4\r\n\r\nbody", want: "501 Not Implemented"},
		{name: "valid chunked", wire: post + "Transfer-Encoding: chunked\r\n\r\n1\r\na\r\n0\r\n\r\n", want: "501 Not Implemented"},
		{name: "matching route", wire: "GET /health?check=true HTTP/1.1\r\nHost: ALPHA.TEST:8080\r\n\r\n", want: "501 Not Implemented"},
		{name: "unknown host", wire: get + "Host: unknown.test\r\n\r\n", want: "404 Not Found"},
		{name: "unknown host with body", wire: "POST /echo HTTP/1.1\r\nHost: unknown.test\r\nContent-Length: 3\r\n\r\nabc", want: "404 Not Found"},
		{name: "unknown host with incomplete body", wire: "POST /echo HTTP/1.1\r\nHost: unknown.test\r\nContent-Length: 3\r\n\r\nab", halfClose: true, want: "400 Bad Request"},
		{name: "missing host", wire: get + "\r\n", want: "400 Bad Request"},
		{name: "truncated body", wire: post + "Content-Length: 5\r\n\r\nab", halfClose: true, want: "400 Bad Request"},
		{name: "invalid chunk size", wire: post + "Transfer-Encoding: chunked\r\n\r\nxyz\r\n", want: "400 Bad Request"},
		{name: "header too large", wire: get + "Host: alpha.test\r\nX: " + strings.Repeat("x", 9*1024) + "\r\n\r\n", want: "431 Request Header Fields Too Large"},
		{name: "start line too large", wire: "GET /" + strings.Repeat("x", 9*1024) + " HTTP/1.1\r\n", want: "414 URI Too Long"},
		{name: "expect continue", wire: post + "Expect: 100-continue\r\nContent-Length: 5\r\n\r\n", want: "417 Expectation Failed"},
		{name: "unsupported version", wire: "GET / HTTP/1.0\r\nHost: alpha.test\r\n\r\n", want: "505 HTTP Version Not Supported"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			conn := dialTestReceiver(t, httpAddr)
			if _, err := io.WriteString(conn, tt.wire); err != nil {
				t.Fatal(err)
			}
			if tt.halfClose {
				if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
					t.Fatal(err)
				}
			}
			requireHTTPStatus(t, conn, tt.want)
		})
	}
}

func TestReceiverHTTPReadTimeout(t *testing.T) {
	routes := testRouter()
	httpAddr, _, _ := startTestReceiver(t, func(conn net.Conn) {
		handleHTTP(conn, 100*time.Millisecond, routes)
	}, handleTCP)

	conn := dialTestReceiver(t, httpAddr)
	requireHTTPStatus(t, conn, "408 Request Timeout")
}

func testRouter() *router.Router {
	return router.New(config.Config{
		UpstreamGroups: map[string][]string{"test": {"example:3000"}},
		Routes: []config.Route{
			{Host: "alpha.test", PathPrefix: "/", Upstream: "test"},
		},
	})
}

func requireHTTPStatus(t *testing.T, conn net.Conn, status string) {
	t.Helper()
	response, err := io.ReadAll(conn)
	want := "HTTP/1.1 " + status + "\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
	if err != nil || string(response) != want {
		t.Errorf("response = %q, %v; want %q", response, err, want)
	}
}

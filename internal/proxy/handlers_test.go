package proxy

import (
	"bufio"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
	"cn-reverse-proxy/internal/logger"
)

func TestReceiverHTTPStatus(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		request, err := readUpstreamRequest(conn)
		if err != nil {
			return err
		}
		if _, err := io.Copy(io.Discard, request.Body); err != nil {
			// Invalid client bodies close the upstream connection before completion.
			return nil
		}
		_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
		return err
	})
	httpAddr, _, _ := startTestReceiver(t, testHTTPHandler(t, upstream).handle, ignoreTestConnection)

	const get = "GET / HTTP/1.1\r\n"
	const post = "POST /echo HTTP/1.1\r\nHost: alpha.test\r\n"
	tests := []struct {
		name      string
		wire      string
		halfClose bool
		want      string
	}{
		{name: "valid length", wire: post + "Content-Length: 4\r\n\r\nbody", want: "200 OK"},
		{name: "valid chunked", wire: post + "Transfer-Encoding: chunked\r\n\r\n1\r\na\r\n0\r\n\r\n", want: "200 OK"},
		{name: "matching route", wire: "GET /health?check=true HTTP/1.1\r\nHost: ALPHA.TEST:8080\r\n\r\n", want: "200 OK"},
		{name: "unknown host", wire: get + "Host: unknown.test\r\n\r\n", want: "404 Not Found"},
		{name: "unknown host with body", wire: "POST /echo HTTP/1.1\r\nHost: unknown.test\r\nContent-Length: 3\r\n\r\nabc", want: "404 Not Found"},
		{name: "unknown host with incomplete body", wire: "POST /echo HTTP/1.1\r\nHost: unknown.test\r\nContent-Length: 3\r\n\r\nab", halfClose: true, want: "400 Bad Request"},
		{name: "invalid connection option", wire: get + "Host: alpha.test\r\nConnection: not a token\r\n\r\n", want: "400 Bad Request"},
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
			if tt.want == "200 OK" {
				method, _, _ := strings.Cut(tt.wire, " ")
				response := readProxyResponse(t, conn, method, 200)
				requireProxyBody(t, response.Body, nil)
				return
			}
			requireHTTPStatus(t, conn, tt.want)
		})
	}
}

func TestReceiverHTTPReadTimeout(t *testing.T) {
	handler := testHTTPHandler(t)
	handler.headerReadTimeout = 100 * time.Millisecond
	httpAddr, _, _ := startTestReceiver(t, handler.handle, ignoreTestConnection)

	conn := dialTestReceiver(t, httpAddr)
	requireHTTPStatus(t, conn, "408 Request Timeout")
}

func testHTTPHandler(t *testing.T, destinations ...string) *httpHandler {
	t.Helper()
	if len(destinations) == 0 {
		destinations = []string{"127.0.0.1:65535"}
	}
	return mustHTTPHandler(t, testHTTPConfig(destinations...), nil)
}

func testHTTPConfig(destinations ...string) config.Config {
	return config.Config{
		LoadBalancingPolicy: "round_robin",
		RateLimit:           config.RateLimit{MaxRequests: 100, WindowSeconds: 60},
		UpstreamGroups:      map[string][]string{"test": destinations},
		Routes: []config.Route{
			{Host: "alpha.test", PathPrefix: "/", Upstream: "test"},
		},
		Timeouts: config.Timeouts{
			HeaderReadSeconds:      5,
			BodyReadSeconds:        5,
			UpstreamConnectSeconds: 2,
			UpstreamIOSeconds:      5,
			DownstreamWriteSeconds: 5,
		},
	}
}

func mustHTTPHandler(t *testing.T, cfg config.Config, now func() time.Time) *httpHandler {
	t.Helper()
	handler, err := newHTTPHandler(cfg, now, discardTestLog())
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func discardTestLog() *logger.Logger {
	return logger.New(io.Discard)
}

func readProxyResponse(t *testing.T, client net.Conn, method string, status int) *httpmsg.Response {
	t.Helper()
	response, err := httpmsg.ReadResponse(bufio.NewReader(client), method)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != status {
		t.Fatalf("status = %d, want %d", response.StatusCode, status)
	}
	return response
}

func requireHTTPStatus(t *testing.T, conn net.Conn, status string) {
	t.Helper()
	response, err := io.ReadAll(conn)
	want := "HTTP/1.1 " + status + "\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"
	if err != nil || string(response) != want {
		t.Errorf("response = %q, %v; want %q", response, err, want)
	}
}

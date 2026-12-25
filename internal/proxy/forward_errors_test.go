package proxy

import (
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

func TestForwardUnavailableUpstreamWithoutFallback(t *testing.T) {
	unavailable, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	destination := unavailable.Addr().String()
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}
	backup := startRawUpstream(t, func(net.Conn) error { return errors.New("failed request was retried") })
	addr, _, _ := startTestReceiver(t, testHTTPHandler(destination, backup).handle, handleTCP)
	requireHTTPStatus(t, sendProxyRequest(t, addr, []byte(routedGET)), badGateway)
}

func TestForwardRejectsInvalidUpstreamResponse(t *testing.T) {
	for _, tt := range []struct {
		name, wire string
	}{
		{"malformed status", "not an HTTP response\r\n"},
		{"invalid connection option", "HTTP/1.1 200 OK\r\nConnection: not a token\r\nContent-Length: 0\r\n\r\n"},
		{"protocol switching", "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: example\r\n\r\n"},
		{"too many informational responses", strings.Repeat("HTTP/1.1 103 Early Hints\r\n\r\n", maxInformationalResponses+1) +
			"HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstream := startRawUpstream(t, func(conn net.Conn) error {
				if _, err := readUpstreamRequest(conn); err != nil {
					return err
				}
				_, err := io.WriteString(conn, tt.wire)
				return err
			})
			addr, _, _ := startTestReceiver(t, testHTTPHandler(upstream).handle, handleTCP)
			requireHTTPStatus(t, sendProxyRequest(t, addr, []byte(routedGET)), badGateway)
		})
	}
}

func TestForwardUpstreamResponseTimeout(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		// The proxy will close our side when its response deadline expires.
		_, err := io.Copy(io.Discard, conn)
		return err
	})
	handler := testHTTPHandler(upstream)
	handler.upstreamIOTimeout = 150 * time.Millisecond
	addr, _, _ := startTestReceiver(t, handler.handle, handleTCP)
	requireHTTPStatus(t, sendProxyRequest(t, addr, []byte(routedGET)), badGateway)
}

func TestForwardClientBodyTimeoutReturns408(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		request, err := readUpstreamRequest(conn)
		if err != nil {
			return err
		}
		_, err = io.Copy(io.Discard, request.Body)
		if !errors.Is(err, io.ErrUnexpectedEOF) {
			return errors.New("proxy did not close the timed-out request body")
		}
		return nil
	})
	handler := testHTTPHandler(upstream)
	handler.bodyReadTimeout = 150 * time.Millisecond
	addr, _, _ := startTestReceiver(t, handler.handle, handleTCP)
	client := sendProxyRequest(t, addr, []byte("POST /echo HTTP/1.1\r\nHost: alpha.test\r\nContent-Length: 5\r\n\r\nab"))
	requireHTTPStatus(t, client, "408 Request Timeout")
}

func TestForwardIncompleteUpstreamBodyClosesDownstream(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		_, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nabc")
		return err
	})
	addr, _, _ := startTestReceiver(t, testHTTPHandler(upstream).handle, handleTCP)
	response := readProxyResponse(t, sendProxyRequest(t, addr, []byte(routedGET)), "GET", 200)
	body, err := io.ReadAll(response.Body)
	if string(body) != "abc" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Errorf("body = %q, %v; want only the partial upstream body and unexpected EOF", body, err)
	}
}

func TestForwardShutdownClosesActiveUpstream(t *testing.T) {
	ready := make(chan struct{})
	upstreamClosed := make(chan error, 1)
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		close(ready)
		_, err := io.Copy(io.Discard, conn)
		upstreamClosed <- err
		return nil
	})
	handler := testHTTPHandler(upstream)
	handler.upstreamIOTimeout = 30 * time.Second
	addr, _, stop := startTestReceiver(t, handler.handle, handleTCP)
	client := sendProxyRequest(t, addr, []byte(routedGET))

	select {
	case <-ready:
	case <-time.After(testTimeout):
		t.Fatal("upstream never received the request")
	}
	stop()
	select {
	case err := <-upstreamClosed:
		if err != nil {
			t.Errorf("upstream connection did not close cleanly: %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("upstream connection stayed open after cancellation")
	}
	requireProxyBody(t, client, nil)
}

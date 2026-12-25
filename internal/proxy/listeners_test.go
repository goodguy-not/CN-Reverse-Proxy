package proxy

import (
	"context"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"
)

const testTimeout = 5 * time.Second

func TestOpenListeners(t *testing.T) {
	httpListener, tcpListener, err := openListeners(net.Listen, "127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer httpListener.Close()
	defer tcpListener.Close()

	httpPort := httpListener.Addr().(*net.TCPAddr).Port
	tcpPort := tcpListener.Addr().(*net.TCPAddr).Port
	if httpPort == 0 || tcpPort == 0 || httpPort == tcpPort {
		t.Errorf("want two distinct bound ports, got HTTP %d and TCP %d", httpPort, tcpPort)
	}
}

func TestOpenListenersFailure(t *testing.T) {
	t.Run("HTTP bind fails", func(t *testing.T) {
		_, _, err := openListeners(net.Listen, "127.0.0.1:65536", "127.0.0.1:0")
		if err == nil || !strings.Contains(err.Error(), "listen for HTTP") {
			t.Errorf("openListeners() error = %v, want HTTP startup error", err)
		}
	})

	t.Run("TCP bind failure closes HTTP listener", func(t *testing.T) {
		var first *net.TCPListener
		listen := func(network, address string) (net.Listener, error) {
			l, err := net.Listen(network, address)
			if err == nil && first == nil {
				first = l.(*net.TCPListener)
				t.Cleanup(func() { first.Close() })
			}
			return l, err
		}

		_, _, err := openListeners(listen, "127.0.0.1:0", "127.0.0.1:65536")
		if err == nil || !strings.Contains(err.Error(), "listen for TCP/SSH") {
			t.Fatalf("openListeners() error = %v, want TCP/SSH startup error", err)
		}
		if first == nil {
			t.Fatal("HTTP listener was never opened")
		}

		// If it was left open, the deadline keeps this check from blocking.
		if err := first.SetDeadline(time.Now()); err == nil {
			conn, err := first.Accept()
			if conn != nil {
				conn.Close()
			}
			if !errors.Is(err, net.ErrClosed) {
				t.Errorf("HTTP listener is still open after startup failure: %v", err)
			}
		} else if !errors.Is(err, net.ErrClosed) {
			t.Errorf("set deadline on HTTP listener: got %v, want net.ErrClosed", err)
		}
	})
}

func TestReceiverDispatchesToEachHandler(t *testing.T) {
	reply := func(message string) connectionHandler {
		return func(conn net.Conn) { _, _ = io.WriteString(conn, message) }
	}
	httpAddr, tcpAddr, _ := startTestReceiver(t, withoutContext(reply("HTTP")), withoutContext(reply("TCP")))

	for _, endpoint := range []struct {
		addr string
		want string
	}{
		{addr: httpAddr, want: "HTTP"},
		{addr: tcpAddr, want: "TCP"},
	} {
		conn := dialTestReceiver(t, endpoint.addr)
		body, err := io.ReadAll(conn)
		if err != nil || string(body) != endpoint.want {
			t.Errorf("receiver at %s returned %q, %v; want %q", endpoint.addr, body, err, endpoint.want)
		}
	}
}

func TestReceiverHandlesClientsConcurrently(t *testing.T) {
	_, tcpAddr, _ := startTestReceiver(t, ignoreTestConnection, withoutContext(holdConnection))
	first := dialTestReceiver(t, tcpAddr)
	expectReady(t, first)
	second := dialTestReceiver(t, tcpAddr)
	expectReady(t, second)
}

func TestReceiverForwardsHTTPWhileTCPIsActive(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		_, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nhello")
		return err
	})
	cfg := testHTTPConfig(upstream)
	cfg.SSHUpstream = startRawUpstream(t, echoTestTCP)
	httpAddr, tcpAddr, _ := startTestReceiver(t, mustHTTPHandler(t, cfg, nil).handle, newTCPForwarder(cfg, discardTestLog()).handle)

	tcp := dialTestReceiver(t, tcpAddr)
	requireTCPEcho(t, tcp, []byte("before HTTP"))

	client := sendProxyRequest(t, httpAddr, []byte(routedGET))
	response := readProxyResponse(t, client, "GET", 200)
	requireProxyBody(t, response.Body, []byte("hello"))

	requireTCPEcho(t, tcp, []byte("after HTTP"))
	closeTestTCPWrite(t, tcp)
	requireProxyBody(t, tcp, nil)
}

func TestReceiverCancellationClosesListenersAndClients(t *testing.T) {
	httpAddr, tcpAddr, stop := startTestReceiver(t, withoutContext(holdConnection), withoutContext(holdConnection))
	httpClient := dialTestReceiver(t, httpAddr)
	tcpClient := dialTestReceiver(t, tcpAddr)
	expectReady(t, httpClient)
	expectReady(t, tcpClient)

	stop()

	for _, client := range []net.Conn{httpClient, tcpClient} {
		if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
			t.Errorf("read after shutdown = %v, want EOF", err)
		}
	}
	for _, addr := range []string{httpAddr, tcpAddr} {
		conn, err := net.DialTimeout("tcp", addr, testTimeout)
		if err == nil {
			conn.Close()
			t.Errorf("listener still accepts connections on %s after shutdown", addr)
		}
	}
}

func withoutContext(handler connectionHandler) func(context.Context, net.Conn) {
	return func(_ context.Context, conn net.Conn) { handler(conn) }
}

func ignoreTestConnection(context.Context, net.Conn) {}

func startTestReceiver(t *testing.T, httpHandler, tcpHandler func(context.Context, net.Conn)) (httpAddr, tcpAddr string, stop func()) {
	t.Helper()
	return startTestReceiverOn(t, "127.0.0.1:0", httpHandler, tcpHandler)
}

func startTestReceiverOn(t *testing.T, httpBind string, httpHandler, tcpHandler func(context.Context, net.Conn)) (httpAddr, tcpAddr string, stop func()) {
	t.Helper()
	httpListener, tcpListener, err := openListeners(net.Listen, httpBind, "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		httpListener.Close()
		tcpListener.Close()
	})

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var serveErr error
	go func() {
		defer close(done)
		serveErr = serveListeners(ctx, httpListener, tcpListener, httpHandler, tcpHandler)
	}()

	stop = func() {
		t.Helper()
		cancel()
		select {
		case <-done:
			if serveErr != nil {
				t.Errorf("serveListeners() error after cancellation: %v", serveErr)
			}
		case <-time.After(testTimeout):
			t.Error("receiver did not shut down after cancellation")
		}
	}
	t.Cleanup(stop)
	return httpListener.Addr().String(), tcpListener.Addr().String(), stop
}

func dialTestReceiver(t *testing.T, addr string) net.Conn {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, testTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { conn.Close() })
	if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
		t.Fatal(err)
	}
	return conn
}

func holdConnection(conn net.Conn) {
	if _, err := io.WriteString(conn, "ready"); err != nil {
		return
	}
	_, _ = io.Copy(io.Discard, conn)
}

func expectReady(t *testing.T, conn net.Conn) {
	t.Helper()
	var message [5]byte
	if _, err := io.ReadFull(conn, message[:]); err != nil || string(message[:]) != "ready" {
		t.Fatalf("client got %q, %v; want a ready handler", message, err)
	}
}

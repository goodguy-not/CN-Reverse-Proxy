package proxy

import (
	"bytes"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"cn-reverse-proxy/internal/config"
)

func TestTCPForwarderPreservesBinaryInBothDirections(t *testing.T) {
	greeting := []byte{0x00, 0xff, 0x80, '\r', '\n'}
	request := []byte{'r', 0x00, 0xfe, 0x80, 'q'}
	response := []byte{0xfa, 'o', 0x00, 'k', 0x81}
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := conn.Write(greeting); err != nil {
			return err
		}
		got := make([]byte, len(request))
		if _, err := io.ReadFull(conn, got); err != nil {
			return err
		}
		if !bytes.Equal(got, request) {
			return fmt.Errorf("upstream received %x, want %x", got, request)
		}
		_, err := conn.Write(response)
		return err
	})
	addr, _ := startTestTCPForwarder(t, upstream)
	client := dialTestReceiver(t, addr)

	// A server greeting arrives before the client sends any bytes.
	requireTCPBytes(t, client, greeting)
	writeTestTCP(t, client, request)
	requireTCPBytes(t, client, response)
	closeTestTCPWrite(t, client)
	requireProxyBody(t, client, nil)
}

func TestTCPForwarderClientHalfClosePreservesUpstreamResponse(t *testing.T) {
	request := []byte{'u', 0x00, 'p', 0xff}
	response := []byte{'d', 0x80, 'o', 0x00, 'w', 'n'}
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		// The response is sent only after the upstream observes client EOF.
		got, err := io.ReadAll(conn)
		if err != nil {
			return err
		}
		if !bytes.Equal(got, request) {
			return fmt.Errorf("upstream received %x before EOF, want %x", got, request)
		}
		_, err = conn.Write(response)
		return err
	})
	addr, _ := startTestTCPForwarder(t, upstream)
	client := dialTestReceiver(t, addr)
	writeTestTCP(t, client, request)
	closeTestTCPWrite(t, client)
	requireProxyBody(t, client, response)
}

func TestTCPForwarderUpstreamHalfClosePreservesClientUpload(t *testing.T) {
	greeting := []byte{'d', 0x00, 0xff}
	tail := []byte{'u', 0x80, 0x00}
	received := make(chan []byte, 1)
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := conn.Write(greeting); err != nil {
			return err
		}
		if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
			return err
		}
		got, err := io.ReadAll(conn)
		if err != nil {
			return err
		}
		received <- got
		return nil
	})
	addr, _ := startTestTCPForwarder(t, upstream)
	client := dialTestReceiver(t, addr)

	// After seeing upstream EOF, the client can still send more data.
	requireProxyBody(t, client, greeting)
	writeTestTCP(t, client, tail)
	closeTestTCPWrite(t, client)
	select {
	case got := <-received:
		if !bytes.Equal(got, tail) {
			t.Errorf("upstream received %x after half-close, want %x", got, tail)
		}
	case <-time.After(testTimeout):
		t.Fatal("upstream did not receive the remaining client data")
	}
}

func TestTCPForwarderUnavailableUpstreamClosesSilently(t *testing.T) {
	unavailable, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer unavailable.Close()

	// Keep the port reserved until the proxy listeners bind.
	addr, _ := startTestTCPForwarder(t, unavailable.Addr().String())
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}
	client := dialTestReceiver(t, addr)
	requireProxyBody(t, client, nil)
}

func TestTCPForwarderConcurrentClients(t *testing.T) {
	upstream := startRawUpstream(t, echoTestTCP)
	addr, _ := startTestTCPForwarder(t, upstream)

	var clients []net.Conn
	for i := range 3 {
		client := dialTestReceiver(t, addr)
		clients = append(clients, client)
		requireTCPEcho(t, client, []byte{0xff, byte(i), 0x00})
	}
	for i, client := range clients {
		requireTCPEcho(t, client, []byte{'b', byte(i), 0x80})
		closeTestTCPWrite(t, client)
		requireProxyBody(t, client, nil)
	}
}

func TestTCPForwarderShutdownClosesBothEndpoints(t *testing.T) {
	upstreamClosed := make(chan error, 1)
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := io.WriteString(conn, "ready"); err != nil {
			return err
		}
		_, err := io.Copy(io.Discard, conn)
		upstreamClosed <- err
		return nil
	})
	addr, stop := startTestTCPForwarder(t, upstream)
	client := dialTestReceiver(t, addr)
	expectReady(t, client)

	stop()
	requireProxyBody(t, client, nil)
	select {
	case err := <-upstreamClosed:
		if err != nil {
			t.Errorf("upstream did not close cleanly: %v", err)
		}
	case <-time.After(testTimeout):
		t.Fatal("upstream stayed open after proxy shutdown")
	}
}

func startTestTCPForwarder(t *testing.T, destination string) (addr string, stop func()) {
	t.Helper()
	cfg := config.Config{
		SSHUpstream: destination,
		Timeouts:    config.Timeouts{UpstreamConnectSeconds: 2},
	}
	_, addr, stop = startTestReceiver(t, ignoreTestConnection, newTCPForwarder(cfg, discardTestLog()).handle)
	return addr, stop
}

func echoTestTCP(conn net.Conn) error {
	_, err := io.Copy(conn, conn)
	return err
}

func requireTCPEcho(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	writeTestTCP(t, conn, payload)
	requireTCPBytes(t, conn, payload)
}

func writeTestTCP(t *testing.T, conn net.Conn, payload []byte) {
	t.Helper()
	if n, err := conn.Write(payload); err != nil || n != len(payload) {
		t.Fatalf("wrote %d of %d TCP bytes: %v", n, len(payload), err)
	}
}

func requireTCPBytes(t *testing.T, conn net.Conn, want []byte) {
	t.Helper()
	got := make([]byte, len(want))
	if _, err := io.ReadFull(conn, got); err != nil || !bytes.Equal(got, want) {
		t.Fatalf("received %x, %v; want %x", got, err, want)
	}
}

func closeTestTCPWrite(t *testing.T, conn net.Conn) {
	t.Helper()
	if err := conn.(*net.TCPConn).CloseWrite(); err != nil {
		t.Fatal(err)
	}
}

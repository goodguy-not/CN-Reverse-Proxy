package proxy

import (
	"bytes"
	"context"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"cn-reverse-proxy/internal/logger"
)

func TestTCPLogLifecycleAndByteCounts(t *testing.T) {
	upstream := startRawUpstream(t, echoTestTCP)
	cfg := testHTTPConfig()
	cfg.SSHUpstream = upstream

	var output bytes.Buffer
	sink := logger.New(&output)
	_, addr, stop := startTestReceiver(t, ignoreTestConnection, newTCPForwarder(cfg, sink).handle)
	client := dialTestReceiver(t, addr)
	payload := append([]byte("opaque-tcp-secret"), 0x00, 0xff)
	requireTCPEcho(t, client, payload)
	closeTestTCPWrite(t, client)
	requireProxyBody(t, client, nil)
	stop()

	records := closeAndReadLog(t, sink, &output)
	requireLogEvents(t, records, "tcp_connection_accepted", "tcp_upstream_dial", "tcp_upstream_connected", "tcp_connection_completed")
	for _, record := range records {
		if record.ConnectionID == "" || record.ConnectionID != records[0].ConnectionID || record.RequestID != "" ||
			record.Protocol != "tcp" || record.ClientIP != "127.0.0.1" || record.Upstream != upstream {
			t.Errorf("incorrect TCP metadata: %+v", record)
		}
	}
	end := records[3]
	if end.Outcome != "completed" || end.DurationMS == nil ||
		end.BytesClientToUpstream == nil || *end.BytesClientToUpstream != int64(len(payload)) ||
		end.BytesUpstreamToClient == nil || *end.BytesUpstreamToClient != int64(len(payload)) {
		t.Errorf("incorrect completion counters: %+v", end)
	}
	if strings.Contains(output.String(), "opaque-tcp-secret") {
		t.Error("raw TCP payload appeared in logs")
	}
}

func TestTCPLogFailedUpstreamDial(t *testing.T) {
	unavailable, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer unavailable.Close()
	cfg := testHTTPConfig()
	cfg.SSHUpstream = unavailable.Addr().String()

	var output bytes.Buffer
	sink := logger.New(&output)
	_, addr, stop := startTestReceiver(t, ignoreTestConnection, newTCPForwarder(cfg, sink).handle)
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}
	requireProxyBody(t, dialTestReceiver(t, addr), nil)
	stop()

	records := closeAndReadLog(t, sink, &output)
	requireLogEvents(t, records, "tcp_connection_accepted", "tcp_upstream_dial", "tcp_upstream_failed", "tcp_connection_completed")
	if records[2].Level != logger.Error || records[2].Category != "tcp_upstream_dial" || records[3].Outcome != "failed" ||
		records[3].BytesClientToUpstream == nil || *records[3].BytesClientToUpstream != 0 ||
		records[3].BytesUpstreamToClient == nil || *records[3].BytesUpstreamToClient != 0 {
		t.Errorf("failed upstream dial logged incorrectly: %+v", records)
	}
}

func TestRunFlushesConnectionCompletionBeforeClosingLog(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := io.WriteString(conn, "ready"); err != nil {
			return err
		}
		_, err := io.Copy(io.Discard, conn)
		return err
	})
	cfg := testHTTPConfig("127.0.0.1:65535")
	cfg.HTTPListenAddr, cfg.TCPListenAddr = "127.0.0.1:0", "127.0.0.1:0"
	cfg.SSHUpstream = upstream
	cfg.Logging.FilePath = filepath.Join(t.TempDir(), "log", "proxy.log")

	ctx, cancel := context.WithCancel(context.Background())
	addrs := make(chan string, 2)
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = run(ctx, cfg, func(network, address string) (net.Listener, error) {
			l, err := net.Listen(network, address)
			if err == nil {
				addrs <- l.Addr().String()
			}
			return l, err
		})
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(testTimeout):
			t.Error("proxy did not exit after cancellation")
		}
	})

	var tcpAddr string
	for range 2 {
		select {
		case tcpAddr = <-addrs:
		case <-done:
			t.Fatalf("proxy exited before opening listeners: %v", runErr)
		case <-time.After(testTimeout):
			t.Fatal("timed out waiting for listener startup")
		}
	}
	client := dialTestReceiver(t, tcpAddr)
	expectReady(t, client)

	cancel()
	select {
	case <-done:
		if runErr != nil {
			t.Fatal(runErr)
		}
	case <-time.After(testTimeout):
		t.Fatal("proxy did not exit during active forwarding")
	}
	requireProxyBody(t, client, nil)

	data, err := os.ReadFile(cfg.Logging.FilePath)
	if err != nil {
		t.Fatal(err)
	}
	records := decodeProxyLog(t, data)
	requireLogEvents(t, records, "proxy_started", "tcp_connection_accepted", "tcp_upstream_dial",
		"tcp_upstream_connected", "tcp_connection_completed", "proxy_stopped")
	end := records[4]
	if end.ConnectionID != records[1].ConnectionID || end.Outcome != "canceled" || end.Category != "canceled" ||
		end.BytesUpstreamToClient == nil || *end.BytesUpstreamToClient != int64(len("ready")) {
		t.Errorf("active connection completion was not preserved: %+v", end)
	}
}

func TestRunRefusesToListenWhenLogCannotOpen(t *testing.T) {
	cfg := testHTTPConfig("127.0.0.1:65535")
	cfg.Logging.FilePath = t.TempDir() // A directory cannot be opened for append.
	called := false
	err := run(context.Background(), cfg, func(string, string) (net.Listener, error) {
		called = true
		return nil, nil
	})
	if err == nil || !strings.Contains(err.Error(), "open proxy log file") || called {
		t.Errorf("run error = %v, listener called = %v; want log startup error before listening", err, called)
	}
}

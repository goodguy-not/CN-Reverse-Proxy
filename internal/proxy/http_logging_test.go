package proxy

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/logger"
)

func TestHTTPLogLifecycleUsesInternalIDAndSafeFields(t *testing.T) {
	const (
		target         = "/inspect?token=query-secret"
		requestBody    = "request-body-secret"
		responseBody   = "response-body-secret"
		incomingID     = "untrusted-client-id"
		authorization  = "authorization-secret"
		cookie         = "request-cookie-secret"
		responseCookie = "response-cookie-secret"
	)
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		request, err := readUpstreamRequest(conn)
		if err != nil {
			return err
		}
		if request.Method != "POST" || request.Target != target {
			return errors.New("request target or method changed during forwarding")
		}
		if ids := request.Headers.Values("X-Request-ID"); len(ids) != 1 || ids[0] != incomingID {
			return errors.New("request ID header behavior changed")
		}
		body, err := io.ReadAll(request.Body)
		if err != nil || string(body) != requestBody {
			return errors.New("request body changed")
		}
		_, err = fmt.Fprintf(conn, "HTTP/1.1 103 Early Hints\r\n\r\n"+
			"HTTP/1.1 201 Created\r\nSet-Cookie: token=%s\r\nContent-Length: %d\r\n\r\n%s",
			responseCookie, len(responseBody), responseBody)
		return err
	})

	var output bytes.Buffer
	sink := logger.New(&output)
	cfg := testHTTPConfig(upstream)
	cfg.Routes = append(cfg.Routes, config.Route{Host: "alpha.test", PathPrefix: "/inspect", Upstream: "test"})
	handler := newLoggedTestHTTPHandler(t, cfg, nil, sink)
	addr, _, stop := startTestReceiver(t, handler.handle, ignoreTestConnection)

	wire := fmt.Sprintf("POST %s HTTP/1.1\r\nHost: ALPHA.TEST:8080\r\nX-Request-ID: %s\r\n"+
		"X-Forwarded-For: 192.0.2.55\r\nAuthorization: Bearer %s\r\nCookie: s=%s\r\n"+
		"Content-Length: %d\r\n\r\n%s", target, incomingID, authorization, cookie, len(requestBody), requestBody)
	client := sendProxyRequest(t, addr, []byte(wire))
	requireProxyBody(t, readProxyResponse(t, client, "POST", 201).Body, []byte(responseBody))
	stop()
	records := closeAndReadLog(t, sink, &output)

	requireLogEvents(t, records, "http_request_received", "http_route_selected", "http_response_ready", "http_request_completed")
	for _, record := range records {
		if record.RequestID == "" || record.RequestID != records[0].RequestID || record.RequestID == incomingID ||
			record.Protocol != "http" || record.ClientIP != "127.0.0.1" {
			t.Errorf("incorrect request metadata: %+v", record)
		}
	}
	head, route, ready, complete := records[0], records[1], records[2], records[3]
	if head.Method != "POST" || head.Host != "ALPHA.TEST:8080" || head.Path != "/inspect" {
		t.Errorf("incorrect request head metadata: %+v", head)
	}
	if route.RouteHost != "alpha.test" || route.PathPrefix != "/inspect" || route.UpstreamGroup != "test" ||
		route.BalancingPolicy != "round_robin" || route.Upstream != upstream {
		t.Errorf("incorrect routing metadata: %+v", route)
	}
	if ready.Status != 201 || complete.Status != 201 || complete.Outcome != "relayed" ||
		complete.Upstream != upstream || complete.DurationMS == nil {
		t.Errorf("incorrect response or completion metadata: %+v, %+v", ready, complete)
	}
	for _, secret := range []string{requestBody, responseBody, incomingID, authorization, cookie, responseCookie, "query-secret", "192.0.2.55"} {
		if strings.Contains(output.String(), secret) {
			t.Errorf("sensitive content appeared in the log: %q", secret)
		}
	}
}

func TestHTTPLogCorrelatesLocalErrorOutcomes(t *testing.T) {
	unavailable, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer unavailable.Close()

	var output bytes.Buffer
	sink := logger.New(&output)
	cfg := testHTTPConfig(unavailable.Addr().String())
	cfg.RateLimit.MaxRequests = 2
	handler := newLoggedTestHTTPHandler(t, cfg, func() time.Time { return time.Unix(1000, 0) }, sink)
	addr, _, stop := startTestReceiver(t, handler.handle, ignoreTestConnection)
	if err := unavailable.Close(); err != nil {
		t.Fatal(err)
	}

	requireHTTPStatus(t, sendProxyRequest(t, addr, []byte("BAD-RAW-SECRET\r\n")), "400 Bad Request")
	requireHTTPStatus(t, sendProxyRequest(t, addr, []byte("GET / HTTP/1.1\r\nHost: unknown.test\r\n\r\n")), "404 Not Found")
	requireHTTPStatus(t, sendProxyRequest(t, addr, []byte(routedGET)), badGateway)
	requireRateLimited(t, sendProxyRequest(t, addr, []byte(routedGET)), "60")
	stop()

	records := closeAndReadLog(t, sink, &output)
	byID := make(map[string][]logger.Record)
	for _, record := range records {
		if record.RequestID == "" {
			t.Fatalf("local error event lacks a request ID: %+v", record)
		}
		byID[record.RequestID] = append(byID[record.RequestID], record)
	}
	if len(byID) != 4 {
		t.Fatalf("logged %d lifecycles, want 4", len(byID))
	}
	expectations := map[int]struct {
		category, outcome string
		level             logger.Level
	}{
		400: {"malformed_request", "rejected", logger.Warn},
		404: {"route_not_found", "rejected", logger.Warn},
		429: {"rate_limited", "rejected", logger.Warn},
		502: {"upstream_dial", "failed", logger.Error},
	}
	for _, group := range byID {
		if len(group) < 3 {
			t.Fatalf("incomplete error lifecycle: %+v", group)
		}
		end := group[len(group)-1]
		want, ok := expectations[end.Status]
		if !ok {
			t.Fatalf("unexpected or repeated completion status: %+v", end)
		}
		delete(expectations, end.Status)
		diagnostic, ready := group[len(group)-3], group[len(group)-2]
		requireLogEvents(t, group[len(group)-3:], "http_error", "http_response_ready", "http_request_completed")
		if end.Outcome != want.outcome || end.Category != want.category || end.DurationMS == nil ||
			diagnostic.Status != end.Status || diagnostic.Category != want.category || diagnostic.Level != want.level ||
			diagnostic.Message != strings.ReplaceAll(want.category, "_", " ") ||
			ready.Status != end.Status {
			t.Errorf("incorrect error lifecycle: %+v", group)
		}
		if end.Status == 429 && (len(group) != 4 || diagnostic.RetryAfterSeconds != 60 || end.Upstream != "" || end.UpstreamGroup != "") {
			t.Errorf("rate-limited request logged a route or omitted Retry-After: %+v", group)
		}
		if end.Status == 400 && (len(group) != 3 || end.Host != "" || end.Path != "") {
			t.Errorf("malformed request logged unparsed fields: %+v", group)
		}
	}
	if strings.Contains(output.String(), "BAD-RAW-SECRET") {
		t.Error("malformed raw request leaked into logs")
	}
}

func TestHTTPLogIncompleteResponseKeepsCommittedStatusAndFailedOutcome(t *testing.T) {
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		_, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 9\r\n\r\nabc")
		return err
	})
	var output bytes.Buffer
	sink := logger.New(&output)
	handler := newLoggedTestHTTPHandler(t, testHTTPConfig(upstream), nil, sink)
	addr, _, stop := startTestReceiver(t, handler.handle, ignoreTestConnection)

	response := readProxyResponse(t, sendProxyRequest(t, addr, []byte(routedGET)), "GET", 200)
	body, err := io.ReadAll(response.Body)
	if string(body) != "abc" || !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatalf("body = %q, %v; want only the truncated upstream body", body, err)
	}
	stop()
	records := closeAndReadLog(t, sink, &output)
	requireLogEvents(t, records, "http_request_received", "http_route_selected", "http_response_ready", "http_error", "http_request_completed")
	if records[3].Category != "upstream_body_truncated" || records[4].Status != 200 || records[4].Outcome != "failed" {
		t.Errorf("truncated response logged incorrectly: %+v", records)
	}
}

func TestHTTPLogOmitsStatusWhenFirstWriteFails(t *testing.T) {
	var output bytes.Buffer
	sink := logger.New(&output)
	trace := &httpTrace{
		ctx: context.Background(), log: sink, start: time.Now(),
		base: logger.Record{RequestID: logger.NewID(), Protocol: "http"},
	}
	writer := &downstreamWriter{destination: rejectedStatusWriter{}, trace: trace, status: 200}
	if _, err := io.WriteString(writer, "HTTP/1.1 200 OK\r\n\r\n"); err == nil {
		t.Fatal("expected a downstream write failure")
	}
	trace.report("downstream_write", "", 0)
	trace.complete()
	records := closeAndReadLog(t, sink, &output)
	requireLogEvents(t, records, "http_response_ready", "http_error", "http_request_completed")
	if records[0].Status != 200 || records[2].Status != 0 || records[2].Outcome != "failed" ||
		strings.Contains(strings.Split(strings.TrimSpace(output.String()), "\n")[2], "\"status\"") {
		t.Errorf("completion claims a status without a successful status write: %+v", records)
	}
}

type rejectedStatusWriter struct{}

func (rejectedStatusWriter) Write([]byte) (int, error) {
	return 0, io.ErrClosedPipe
}

func newLoggedTestHTTPHandler(t *testing.T, cfg config.Config, now func() time.Time, sink *logger.Logger) *httpHandler {
	t.Helper()
	handler, err := newHTTPHandler(cfg, now, sink)
	if err != nil {
		t.Fatal(err)
	}
	return handler
}

func closeAndReadLog(t *testing.T, sink *logger.Logger, output *bytes.Buffer) []logger.Record {
	t.Helper()
	if err := sink.Close(); err != nil {
		t.Fatal(err)
	}
	return decodeProxyLog(t, output.Bytes())
}

func decodeProxyLog(t *testing.T, data []byte) []logger.Record {
	t.Helper()
	if len(data) == 0 {
		return nil
	}
	var records []logger.Record
	for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		var record logger.Record
		if err := json.Unmarshal(line, &record); err != nil {
			t.Fatalf("invalid JSON Lines record %q: %v", line, err)
		}
		records = append(records, record)
	}
	return records
}

func requireLogEvents(t *testing.T, records []logger.Record, want ...string) {
	t.Helper()
	if len(records) != len(want) {
		t.Fatalf("log records = %+v, want events %q", records, want)
	}
	for i, event := range want {
		if records[i].Event != event {
			t.Fatalf("event %d = %q, want %q", i, records[i].Event, event)
		}
	}
}

package proxy

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"cn-reverse-proxy/internal/httpmsg"
	"cn-reverse-proxy/internal/logger"
)

func logEvent(sink *logger.Logger, record logger.Record) {
	if record.Category != "" {
		record.Message = strings.ReplaceAll(record.Category, "_", " ")
	}
	if err := sink.Log(record); err != nil {
		// Report sink failures on stderr without using the failing logger again.
		log.Printf("proxy log write failed event=%s request_id=%q connection_id=%q error=%v", record.Event, record.RequestID, record.ConnectionID, err)
	}
}

func peerIP(addr net.Addr) string {
	peer, ok := addr.(*net.TCPAddr)
	if !ok || peer == nil {
		return ""
	}
	ip, ok := netip.AddrFromSlice(peer.IP)
	if !ok {
		return ""
	}
	return ip.Unmap().String()
}

func timeoutCategory(category string, err error) string {
	var timeout interface{ Timeout() bool }
	if errors.Is(err, httpmsg.ErrTimeout) || (errors.As(err, &timeout) && timeout.Timeout()) {
		return category + "_timeout"
	}
	return category
}

type httpTrace struct {
	ctx      context.Context
	log      *logger.Logger
	start    time.Time
	base     logger.Record
	status   int
	outcome  string
	category string
}

func (t *httpTrace) event(level logger.Level, name string) logger.Record {
	record := t.base
	record.Level = level
	record.Event = name
	return record
}

func (t *httpTrace) report(category, status string, retryAfter int64) {
	code := statusCode(status)
	level, outcome := logger.Error, "failed"
	switch {
	case t.ctx.Err() != nil:
		level, outcome, category = logger.Info, "canceled", "canceled"
		code, retryAfter = t.status, 0
	case category == "client_closed":
		level, outcome = logger.Info, "closed"
	case code >= 400 && code < 500 || code == 501 || code == 505:
		level, outcome = logger.Warn, "rejected"
	}
	if code == 0 {
		code = t.status
	}
	t.outcome, t.category = outcome, category
	record := t.event(level, "http_error")
	record.Status, record.RetryAfterSeconds = code, retryAfter
	record.Outcome, record.Category = outcome, category
	logEvent(t.log, record)
}

func (t *httpTrace) complete() {
	if t.status == 0 && t.ctx.Err() != nil && t.outcome != "canceled" {
		t.report("canceled", "", 0)
	}
	elapsed := time.Since(t.start).Milliseconds()
	record := t.event(logger.Info, "http_request_completed")
	record.Status = t.status
	record.Outcome, record.Category = t.outcome, t.category
	record.DurationMS = &elapsed
	logEvent(t.log, record)
}

func (t *httpTrace) clientError(err error, body bool, fallback string) string {
	status, category := fallback, "client_read"
	switch {
	case errors.Is(err, httpmsg.ErrUnsupported):
		status, category = "501 Not Implemented", "unsupported_request"
	case errors.Is(err, httpmsg.ErrUnsupportedVersion):
		status, category = "505 HTTP Version Not Supported", "unsupported_version"
	case errors.Is(err, httpmsg.ErrTimeout):
		status, category = "408 Request Timeout", "client_read_timeout"
	case errors.Is(err, httpmsg.ErrHeaderTooLarge):
		status, category = "431 Request Header Fields Too Large", "header_limit"
	case errors.Is(err, httpmsg.ErrStartLineTooLarge):
		status, category = "414 URI Too Long", "request_line_limit"
	case errors.Is(err, httpmsg.ErrMalformed), errors.Is(err, io.ErrUnexpectedEOF):
		status, category = "400 Bad Request", "malformed_request"
		if body {
			category = "invalid_request_body"
		}
	case body:
		category = "client_body_read"
	case errors.Is(err, io.EOF):
		category = "client_closed"
	}
	t.report(category, status, 0)
	return status
}

func (t *httpTrace) gatewayError(category string, err error) string {
	t.report(timeoutCategory(category, err), badGateway, 0)
	return badGateway
}

func statusCode(status string) int {
	code, _, _ := strings.Cut(status, " ")
	n, _ := strconv.Atoi(code)
	return n
}

type downstreamWriter struct {
	destination io.Writer
	trace       *httpTrace
	status      int
	attempted   bool
	writeFailed bool
}

func (w *downstreamWriter) Write(p []byte) (int, error) {
	first := !w.attempted
	if first {
		w.attempted = true
		record := w.trace.event(logger.Info, "http_response_ready")
		record.Status = w.status
		logEvent(w.trace.log, record)
	}
	n, err := w.destination.Write(p)
	if first {
		// The encoder writes the status line and headers together first.
		if end := bytes.Index(p, []byte("\r\n")); end >= 0 && n >= end+2 {
			w.trace.status = w.status
		}
	}
	if err == nil && n != len(p) {
		err = io.ErrShortWrite
	}
	if err != nil {
		w.writeFailed = true
	}
	return n, err
}

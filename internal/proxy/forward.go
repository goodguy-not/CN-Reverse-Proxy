package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"cn-reverse-proxy/internal/httpmsg"
)

const (
	badGateway                = "502 Bad Gateway"
	maxInformationalResponses = 8
)

func (h *httpHandler) forward(ctx context.Context, client net.Conn, request *httpmsg.Request, destination string, trace *httpTrace) string {
	upstream, err := h.dialer.DialContext(ctx, "tcp", destination)
	if err != nil {
		return trace.gatewayError("upstream_dial", err)
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()

	if err := client.SetReadDeadline(time.Now().Add(h.bodyReadTimeout)); err != nil {
		return trace.clientError(err, true, "")
	}
	if err := upstream.SetWriteDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return trace.gatewayError("upstream_request_write", err)
	}

	outgoing := *request
	outgoing.Body = clientBodyReader{source: request.Body}
	if err := httpmsg.WriteRequest(upstream, &outgoing, destination, client.RemoteAddr()); err != nil {
		// Parser errors retain their client-side category through the encoder.
		// An upstream socket write error does not have the client body marker.
		if errors.Is(err, errClientBody) {
			return trace.clientError(err, true, "400 Bad Request")
		}
		return trace.gatewayError("upstream_request_write", err)
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return trace.clientError(err, true, "")
	}

	// Start a fresh upstream deadline for the response head and body.
	if err := upstream.SetDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return trace.gatewayError("upstream_response_parse", err)
	}
	response, err := readFinalResponse(bufio.NewReader(upstream), request.Method)
	if err != nil {
		return trace.gatewayError("upstream_response_parse", err)
	}
	if err := upstream.SetReadDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return trace.gatewayError("upstream_body_read", err)
	}
	if err := client.SetWriteDeadline(time.Now().Add(h.downstreamWriteTimeout)); err != nil {
		trace.report(timeoutCategory("downstream_write", err), "", 0)
		return ""
	}
	writer := &downstreamWriter{destination: client, trace: trace, status: response.StatusCode}
	if err := httpmsg.WriteResponse(writer, response, request.Method); err != nil {
		if !writer.attempted {
			return trace.gatewayError("upstream_response_encode", err)
		}
		switch {
		case writer.writeFailed:
			trace.report(timeoutCategory("downstream_write", err), "", 0)
		case errors.Is(err, io.ErrUnexpectedEOF):
			trace.report("upstream_body_truncated", "", 0)
		default:
			trace.report(timeoutCategory("upstream_body_read", err), "", 0)
		}
		return ""
	}
	trace.outcome = "relayed"
	return ""
}

func readFinalResponse(reader *bufio.Reader, method string) (*httpmsg.Response, error) {
	for skipped := 0; ; skipped++ {
		response, err := httpmsg.ReadResponse(reader, method)
		if err != nil {
			return nil, err
		}
		if response.StatusCode >= 200 {
			return response, nil
		}
		if response.StatusCode == 101 {
			return nil, fmt.Errorf("%w: upstream protocol switch", httpmsg.ErrUnsupported)
		}
		if skipped == maxInformationalResponses {
			return nil, errors.New("too many informational upstream responses")
		}
		if err := httpmsg.ValidateConnectionOptions(response.Headers); err != nil {
			return nil, err
		}
	}
}

var errClientBody = errors.New("read client HTTP body")

type clientBodyReader struct {
	source io.Reader
}

func (r clientBodyReader) Read(p []byte) (int, error) {
	n, err := r.source.Read(p)
	if err != nil && err != io.EOF {
		return n, fmt.Errorf("%w: %w", errClientBody, err)
	}
	return n, err
}

package proxy

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
	"cn-reverse-proxy/internal/router"
)

type httpHandler struct {
	routes                 *router.Router
	dialer                 net.Dialer
	headerReadTimeout      time.Duration
	bodyReadTimeout        time.Duration
	upstreamIOTimeout      time.Duration
	downstreamWriteTimeout time.Duration
}

func newHTTPHandler(cfg config.Config) *httpHandler {
	return &httpHandler{
		routes:                 router.New(cfg),
		dialer:                 net.Dialer{Timeout: time.Duration(cfg.Timeouts.UpstreamConnectSeconds) * time.Second},
		headerReadTimeout:      time.Duration(cfg.Timeouts.HeaderReadSeconds) * time.Second,
		bodyReadTimeout:        time.Duration(cfg.Timeouts.BodyReadSeconds) * time.Second,
		upstreamIOTimeout:      time.Duration(cfg.Timeouts.UpstreamIOSeconds) * time.Second,
		downstreamWriteTimeout: time.Duration(cfg.Timeouts.DownstreamWriteSeconds) * time.Second,
	}
}

func (h *httpHandler) handle(ctx context.Context, client net.Conn) {
	status := h.process(ctx, client)
	if status == "" || ctx.Err() != nil {
		return
	}
	if err := client.SetWriteDeadline(time.Now().Add(h.downstreamWriteTimeout)); err != nil {
		return
	}
	if _, err := io.WriteString(client, "HTTP/1.1 "+status+"\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"); err != nil {
		return
	}

	// Allow a generated error response to reach clients that are still sending
	// request bytes. This cleanup is bounded by both time and byte count.
	if tcpConn, ok := client.(*net.TCPConn); ok && tcpConn.CloseWrite() == nil {
		if err := client.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err == nil {
			_, _ = io.CopyN(io.Discard, client, 32*1024)
		}
	}
}

func (h *httpHandler) process(ctx context.Context, client net.Conn) string {
	if err := client.SetReadDeadline(time.Now().Add(h.headerReadTimeout)); err != nil {
		return ""
	}
	request, err := httpmsg.ReadRequest(bufio.NewReader(client))
	if err != nil {
		return clientErrorStatus(err)
	}
	if err := httpmsg.ValidateConnectionOptions(request.Headers); err != nil {
		return clientErrorStatus(err)
	}
	if len(request.Headers.Values("Expect")) > 0 {
		return "417 Expectation Failed"
	}

	group, err := h.routes.Match(request)
	if errors.Is(err, router.ErrNoRoute) {
		// Preserve malformed-body handling for requests with no route.
		if err := client.SetReadDeadline(time.Now().Add(h.bodyReadTimeout)); err != nil {
			return ""
		}
		if _, err := io.Copy(io.Discard, request.Body); err != nil {
			return clientErrorStatus(err)
		}
		return "404 Not Found"
	}
	if err != nil || len(group.Destinations) == 0 {
		return badGateway
	}
	return h.forward(ctx, client, request, group.Destinations[0])
}

func clientErrorStatus(err error) string {
	switch {
	case errors.Is(err, httpmsg.ErrUnsupported):
		return "501 Not Implemented"
	case errors.Is(err, httpmsg.ErrUnsupportedVersion):
		return "505 HTTP Version Not Supported"
	case errors.Is(err, httpmsg.ErrTimeout):
		return "408 Request Timeout"
	case errors.Is(err, httpmsg.ErrHeaderTooLarge):
		return "431 Request Header Fields Too Large"
	case errors.Is(err, httpmsg.ErrStartLineTooLarge):
		return "414 URI Too Long"
	case errors.Is(err, httpmsg.ErrMalformed), errors.Is(err, io.ErrUnexpectedEOF):
		return "400 Bad Request"
	default:
		return ""
	}
}

func handleTCP(_ net.Conn) {
	// The receiver closes the connection when this handler returns.
	// SSH forwarding will be added in a later milestone.
}

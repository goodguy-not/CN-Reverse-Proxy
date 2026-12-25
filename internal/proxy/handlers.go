package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strconv"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/httpmsg"
	"cn-reverse-proxy/internal/loadbalancer"
	"cn-reverse-proxy/internal/ratelimit"
	"cn-reverse-proxy/internal/router"
)

type httpHandler struct {
	routes                 *router.Router
	balancer               *loadbalancer.Balancer
	limiter                *ratelimit.Limiter
	dialer                 net.Dialer
	headerReadTimeout      time.Duration
	bodyReadTimeout        time.Duration
	upstreamIOTimeout      time.Duration
	downstreamWriteTimeout time.Duration
}

func newHTTPHandler(cfg config.Config, now func() time.Time) (*httpHandler, error) {
	balancer, err := loadbalancer.New(cfg.LoadBalancingPolicy, cfg.UpstreamGroups)
	if err != nil {
		return nil, fmt.Errorf("initialize HTTP load balancer: %w", err)
	}
	limiter, err := ratelimit.New(cfg.RateLimit.MaxRequests, time.Duration(cfg.RateLimit.WindowSeconds)*time.Second, now)
	if err != nil {
		return nil, fmt.Errorf("initialize HTTP rate limiter: %w", err)
	}

	return &httpHandler{
		routes:                 router.New(cfg),
		balancer:               balancer,
		limiter:                limiter,
		dialer:                 net.Dialer{Timeout: time.Duration(cfg.Timeouts.UpstreamConnectSeconds) * time.Second},
		headerReadTimeout:      time.Duration(cfg.Timeouts.HeaderReadSeconds) * time.Second,
		bodyReadTimeout:        time.Duration(cfg.Timeouts.BodyReadSeconds) * time.Second,
		upstreamIOTimeout:      time.Duration(cfg.Timeouts.UpstreamIOSeconds) * time.Second,
		downstreamWriteTimeout: time.Duration(cfg.Timeouts.DownstreamWriteSeconds) * time.Second,
	}, nil
}

func (h *httpHandler) handle(ctx context.Context, client net.Conn) {
	status, retryAfter := h.process(ctx, client)
	if status == "" || ctx.Err() != nil {
		return
	}
	if err := client.SetWriteDeadline(time.Now().Add(h.downstreamWriteTimeout)); err != nil {
		return
	}
	head := "HTTP/1.1 " + status + "\r\nConnection: close\r\nContent-Length: 0\r\n"
	if retryAfter > 0 {
		head += "Retry-After: " + strconv.FormatInt(retryAfter, 10) + "\r\n"
	}
	if _, err := io.WriteString(client, head+"\r\n"); err != nil {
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

func (h *httpHandler) process(ctx context.Context, client net.Conn) (status string, retryAfter int64) {
	if err := client.SetReadDeadline(time.Now().Add(h.headerReadTimeout)); err != nil {
		return "", 0
	}
	request, err := httpmsg.ReadRequest(bufio.NewReader(client))
	if err != nil {
		return clientErrorStatus(err), 0
	}
	if err := httpmsg.ValidateConnectionOptions(request.Headers); err != nil {
		return clientErrorStatus(err), 0
	}
	if len(request.Headers.Values("Expect")) > 0 {
		return "417 Expectation Failed", 0
	}

	decision, err := h.limiter.Allow(client.RemoteAddr())
	if err != nil {
		return "500 Internal Server Error", 0
	}
	if !decision.Allowed {
		return "429 Too Many Requests", decision.RetryAfterSeconds
	}

	group, err := h.routes.Match(request)
	if errors.Is(err, router.ErrNoRoute) {
		// Preserve malformed-body handling for requests with no route.
		if err := client.SetReadDeadline(time.Now().Add(h.bodyReadTimeout)); err != nil {
			return "", 0
		}
		if _, err := io.Copy(io.Discard, request.Body); err != nil {
			return clientErrorStatus(err), 0
		}
		return "404 Not Found", 0
	}
	if err != nil {
		return badGateway, 0
	}

	destination, err := h.balancer.Next(group.Name)
	if err != nil {
		return badGateway, 0
	}
	return h.forward(ctx, client, request, destination), 0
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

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
	"cn-reverse-proxy/internal/logger"
	"cn-reverse-proxy/internal/ratelimit"
	"cn-reverse-proxy/internal/router"
)

type httpHandler struct {
	log                    *logger.Logger
	balancingPolicy        string
	routes                 *router.Router
	balancer               *loadbalancer.Balancer
	limiter                *ratelimit.Limiter
	dialer                 net.Dialer
	headerReadTimeout      time.Duration
	bodyReadTimeout        time.Duration
	upstreamIOTimeout      time.Duration
	downstreamWriteTimeout time.Duration
}

func newHTTPHandler(cfg config.Config, now func() time.Time, sink *logger.Logger) (*httpHandler, error) {
	balancer, err := loadbalancer.New(cfg.LoadBalancingPolicy, cfg.UpstreamGroups)
	if err != nil {
		return nil, fmt.Errorf("initialize HTTP load balancer: %w", err)
	}
	limiter, err := ratelimit.New(cfg.RateLimit.MaxRequests, time.Duration(cfg.RateLimit.WindowSeconds)*time.Second, now)
	if err != nil {
		return nil, fmt.Errorf("initialize HTTP rate limiter: %w", err)
	}

	return &httpHandler{
		log:                    sink,
		balancingPolicy:        cfg.LoadBalancingPolicy,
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
	trace := &httpTrace{
		ctx:   ctx,
		log:   h.log,
		start: time.Now(),
		base: logger.Record{
			RequestID: logger.NewID(),
			Protocol:  "http",
			ClientIP:  peerIP(client.RemoteAddr()),
		},
	}
	defer trace.complete()

	status, retryAfter := h.process(ctx, client, trace)
	if status == "" || ctx.Err() != nil {
		return
	}
	if err := client.SetWriteDeadline(time.Now().Add(h.downstreamWriteTimeout)); err != nil {
		trace.report(timeoutCategory("downstream_write", err), "", 0)
		return
	}
	head := "HTTP/1.1 " + status + "\r\nConnection: close\r\nContent-Length: 0\r\n"
	if retryAfter > 0 {
		head += "Retry-After: " + strconv.FormatInt(retryAfter, 10) + "\r\n"
	}
	writer := &downstreamWriter{destination: client, trace: trace, status: statusCode(status)}
	if _, err := io.WriteString(writer, head+"\r\n"); err != nil {
		trace.report(timeoutCategory("downstream_write", err), "", 0)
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

func (h *httpHandler) process(ctx context.Context, client net.Conn, trace *httpTrace) (status string, retryAfter int64) {
	if err := client.SetReadDeadline(time.Now().Add(h.headerReadTimeout)); err != nil {
		return trace.clientError(err, false, ""), 0
	}
	request, err := httpmsg.ReadRequest(bufio.NewReader(client))
	if err != nil {
		return trace.clientError(err, false, ""), 0
	}
	trace.base.Method, trace.base.Host, trace.base.Path = request.Method, request.Host, request.Path
	logEvent(h.log, trace.event(logger.Info, "http_request_received"))
	if err := httpmsg.ValidateConnectionOptions(request.Headers); err != nil {
		return trace.clientError(err, false, ""), 0
	}
	if len(request.Headers.Values("Expect")) > 0 {
		const status = "417 Expectation Failed"
		trace.report("unsupported_expectation", status, 0)
		return status, 0
	}

	decision, err := h.limiter.Allow(client.RemoteAddr())
	if err != nil {
		const status = "500 Internal Server Error"
		trace.report("invalid_peer", status, 0)
		return status, 0
	}
	if !decision.Allowed {
		const status = "429 Too Many Requests"
		trace.report("rate_limited", status, decision.RetryAfterSeconds)
		return status, decision.RetryAfterSeconds
	}

	match, err := h.routes.Match(request)
	if errors.Is(err, router.ErrNoRoute) {
		// Preserve malformed-body handling for requests with no route.
		trace.report("route_not_found", "404 Not Found", 0)
		if err := client.SetReadDeadline(time.Now().Add(h.bodyReadTimeout)); err != nil {
			return trace.clientError(err, true, ""), 0
		}
		if _, err := io.Copy(io.Discard, request.Body); err != nil {
			return trace.clientError(err, true, ""), 0
		}
		return "404 Not Found", 0
	}
	if err != nil {
		return trace.gatewayError("route_selection", err), 0
	}

	destination, err := h.balancer.Next(match.Name)
	trace.base.RouteHost, trace.base.PathPrefix = match.Host, match.PathPrefix
	trace.base.UpstreamGroup, trace.base.BalancingPolicy = match.Name, h.balancingPolicy
	trace.base.Upstream = destination
	logEvent(h.log, trace.event(logger.Info, "http_route_selected"))
	if err != nil {
		return trace.gatewayError("upstream_selection", err), 0
	}
	return h.forward(ctx, client, request, destination, trace), 0
}

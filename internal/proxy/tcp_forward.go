package proxy

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/logger"
)

type tcpForwarder struct {
	destination string
	dialer      net.Dialer
	log         *logger.Logger
}

func newTCPForwarder(cfg config.Config, sink *logger.Logger) *tcpForwarder {
	return &tcpForwarder{
		destination: cfg.SSHUpstream,
		dialer:      net.Dialer{Timeout: time.Duration(cfg.Timeouts.UpstreamConnectSeconds) * time.Second},
		log:         sink,
	}
}

func (f *tcpForwarder) handle(ctx context.Context, client net.Conn) {
	start := time.Now()
	record := logger.Record{
		ConnectionID: logger.NewID(),
		Protocol:     "tcp",
		ClientIP:     peerIP(client.RemoteAddr()),
		Upstream:     f.destination,
	}
	emit := func(level logger.Level, event string) {
		entry := record
		entry.Level, entry.Event = level, event
		logEvent(f.log, entry)
	}

	var toUpstream, toClient int64
	defer func() {
		elapsed := time.Since(start).Milliseconds()
		record.DurationMS = &elapsed
		record.BytesClientToUpstream, record.BytesUpstreamToClient = &toUpstream, &toClient
		emit(logger.Info, "tcp_connection_completed")
	}()

	emit(logger.Info, "tcp_connection_accepted")
	emit(logger.Info, "tcp_upstream_dial")
	upstream, err := f.dialer.DialContext(ctx, "tcp", f.destination)
	if err != nil {
		record.Outcome, record.Category = "failed", timeoutCategory("tcp_upstream_dial", err)
		level := logger.Error
		if ctx.Err() != nil {
			record.Outcome, record.Category = "canceled", "canceled"
			level = logger.Info
		}
		emit(level, "tcp_upstream_failed")
		return // The receiver closes the client socket when the handler returns.
	}
	defer upstream.Close()
	emit(logger.Info, "tcp_upstream_connected")

	toUpstream, toClient, err = relayTCP(ctx, client, upstream)
	record.Outcome = "completed"
	if err != nil {
		record.BytesClientToUpstream, record.BytesUpstreamToClient = &toUpstream, &toClient
		if ctx.Err() != nil {
			record.Outcome, record.Category = "canceled", "canceled"
		} else {
			record.Outcome, record.Category = "failed", timeoutCategory("tcp_forward", err)
			emit(logger.Error, "tcp_forward_failed")
		}
	}
}

func relayTCP(ctx context.Context, client, upstream net.Conn) (toUpstream, toClient int64, relayErr error) {
	abort := sync.OnceFunc(func() {
		client.Close()
		upstream.Close()
	})
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		abort()
		close(cancelDone)
	})
	defer func() {
		if !stop() {
			<-cancelDone
		}
	}()

	var copies sync.WaitGroup
	var firstError sync.Once
	copyDirection := func(dst, src net.Conn, count *int64) {
		defer copies.Done()
		n, err := copyTCP(dst, src)
		*count = n
		if err != nil {
			firstError.Do(func() {
				relayErr = err
				abort()
			})
		}
	}

	copies.Add(2)
	go copyDirection(upstream, client, &toUpstream)
	go copyDirection(client, upstream, &toClient)
	copies.Wait()
	return toUpstream, toClient, relayErr
}

func copyTCP(dst, src net.Conn) (int64, error) {
	n, err := io.Copy(dst, src)
	if err != nil {
		return n, err
	}
	// A normal EOF ends only this direction of the stream.
	if conn, ok := dst.(interface{ CloseWrite() error }); ok {
		return n, conn.CloseWrite()
	}
	return n, nil
}

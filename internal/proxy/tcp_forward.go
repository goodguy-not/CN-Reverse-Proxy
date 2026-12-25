package proxy

import (
	"context"
	"io"
	"net"
	"sync"
	"time"

	"cn-reverse-proxy/internal/config"
)

type tcpForwarder struct {
	destination string
	dialer      net.Dialer
}

func newTCPForwarder(cfg config.Config) *tcpForwarder {
	return &tcpForwarder{
		destination: cfg.SSHUpstream,
		dialer:      net.Dialer{Timeout: time.Duration(cfg.Timeouts.UpstreamConnectSeconds) * time.Second},
	}
}

func (f *tcpForwarder) handle(ctx context.Context, client net.Conn) {
	upstream, err := f.dialer.DialContext(ctx, "tcp", f.destination)
	if err != nil {
		return // The receiver closes the client socket when the handler returns.
	}
	defer upstream.Close()

	relayTCP(ctx, client, upstream)
}

func relayTCP(ctx context.Context, client, upstream net.Conn) {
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
	copyDirection := func(dst, src net.Conn) {
		defer copies.Done()
		if err := copyTCP(dst, src); err != nil {
			abort()
		}
	}

	copies.Add(2)
	go copyDirection(upstream, client)
	go copyDirection(client, upstream)
	copies.Wait()
}

func copyTCP(dst, src net.Conn) error {
	if _, err := io.Copy(dst, src); err != nil {
		return err
	}
	// A normal EOF ends only this direction of the stream.
	if conn, ok := dst.(interface{ CloseWrite() error }); ok {
		return conn.CloseWrite()
	}
	return nil
}

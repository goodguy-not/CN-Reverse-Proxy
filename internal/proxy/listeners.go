package proxy

import (
	"context"
	"errors"
	"fmt"
	"log"
	"net"
	"sync"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/logger"
)

type connectionHandler func(net.Conn)

func Run(ctx context.Context, cfg config.Config) error {
	return run(ctx, cfg, net.Listen)
}

func run(ctx context.Context, cfg config.Config, listen func(string, string) (net.Listener, error)) (err error) {
	if ctx.Err() != nil {
		return nil
	}
	sink, err := logger.Open(cfg.Logging.FilePath)
	if err != nil {
		return err
	}
	defer func() {
		err = errors.Join(err, sink.Close())
	}()

	handler, err := newHTTPHandler(cfg, nil, sink)
	if err != nil {
		return err
	}
	httpListener, tcpListener, err := openListeners(listen, cfg.HTTPListenAddr, cfg.TCPListenAddr)
	if err != nil {
		logEvent(sink, logger.Record{Level: logger.Error, Event: "proxy_start_failed", Category: "listener_bind"})
		return err
	}

	log.Printf("HTTP listening on %s", httpListener.Addr())
	log.Printf("TCP/SSH listening on %s", tcpListener.Addr())

	logEvent(sink, logger.Record{Level: logger.Info, Event: "proxy_started"})
	err = serveListeners(ctx, httpListener, tcpListener, handler.handle, newTCPForwarder(cfg, sink).handle)
	if err != nil {
		logEvent(sink, logger.Record{Level: logger.Error, Event: "proxy_listener_failed", Category: "listener_accept"})
	}
	logEvent(sink, logger.Record{Level: logger.Info, Event: "proxy_stopped"})
	return err
}

func openListeners(listen func(string, string) (net.Listener, error), httpAddr, tcpAddr string) (net.Listener, net.Listener, error) {
	httpListener, err := listen("tcp", httpAddr)
	if err != nil {
		return nil, nil, fmt.Errorf("listen for HTTP on %s: %w", httpAddr, err)
	}

	tcpListener, err := listen("tcp", tcpAddr)
	if err != nil {
		httpListener.Close()
		return nil, nil, fmt.Errorf("listen for TCP/SSH on %s: %w", tcpAddr, err)
	}
	return httpListener, tcpListener, nil
}

func serveListeners(ctx context.Context, httpListener, tcpListener net.Listener, httpHandler, tcpHandler func(context.Context, net.Conn)) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	received := &connections{active: make(map[net.Conn]struct{})}
	results := make(chan error, 2)
	go received.accept(httpListener, "HTTP", func(conn net.Conn) {
		httpHandler(ctx, conn)
	}, results)
	go received.accept(tcpListener, "TCP/SSH", func(conn net.Conn) {
		tcpHandler(ctx, conn)
	}, results)

	var err error
	remaining := 2
	select {
	case <-ctx.Done():
	case err = <-results:
		remaining--
	}

	cancel() // Interrupt upstream dials and close upstream sockets before waiting.

	// Stop both accept loops before closing connections. After the loops exit,
	// no more connections can be registered or added to the wait group.
	httpListener.Close()
	tcpListener.Close()
	for range remaining {
		<-results
	}
	received.closeAndWait()
	return err
}

type connections struct {
	mu      sync.Mutex
	active  map[net.Conn]struct{}
	workers sync.WaitGroup
}

func (c *connections) accept(listener net.Listener, label string, handle connectionHandler, results chan<- error) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			results <- fmt.Errorf("accept %s connection: %w", label, err)
			return
		}
		c.start(conn, handle)
	}
}

func (c *connections) start(conn net.Conn, handle connectionHandler) {
	c.mu.Lock()
	c.active[conn] = struct{}{}
	c.mu.Unlock()

	c.workers.Add(1)
	go func() {
		defer func() {
			conn.Close()
			c.mu.Lock()
			delete(c.active, conn)
			c.mu.Unlock()
			c.workers.Done()
		}()

		handle(conn)
	}()
}

func (c *connections) closeAndWait() {
	c.mu.Lock()
	for conn := range c.active {
		conn.Close()
	}
	c.mu.Unlock()
	c.workers.Wait()
}

package proxy

import (
	"fmt"
	"io"
	"log"
	"net"
	"time"
)

func Run(httpAddr, tcpAddr string) error {
	httpListener, err := net.Listen("tcp", httpAddr)
	if err != nil {
		return fmt.Errorf("listen for HTTP on %s: %w", httpAddr, err)
	}
	defer httpListener.Close()

	tcpListener, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		return fmt.Errorf("listen for TCP/SSH on %s: %w", tcpAddr, err)
	}
	defer tcpListener.Close()

	log.Printf("HTTP listening on %s (501 placeholder)", httpListener.Addr())
	log.Printf("TCP/SSH listening on %s (close-only placeholder)", tcpListener.Addr())

	errs := make(chan error, 2)
	go func() {
		errs <- fmt.Errorf("accept HTTP connection: %w", serve(httpListener, respondNotImplemented))
	}()
	go func() {
		errs <- fmt.Errorf("accept TCP/SSH connection: %w", serve(tcpListener, func(net.Conn) {
			// Milestone 1 placeholder. The accept loop closes the connection.
		}))
	}()

	return <-errs
}

func serve(listener net.Listener, handle func(net.Conn)) error {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return err
		}

		go func(conn net.Conn) {
			defer conn.Close()
			handle(conn)
		}(conn)
	}
}

func respondNotImplemented(conn net.Conn) {
	// Milestone 1 placeholder. Send a fixed response without parsing a request.
	const response = "HTTP/1.1 501 Not Implemented\r\n" +
		"Connection: close\r\n" +
		"Content-Length: 0\r\n\r\n"

	if err := conn.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return
	}
	if _, err := io.WriteString(conn, response); err != nil {
		return
	}

	// Let the client see EOF, then briefly drain incoming bytes before closing.
	if tcpConn, ok := conn.(*net.TCPConn); ok && tcpConn.CloseWrite() == nil {
		_, _ = io.Copy(io.Discard, conn)
	}
}

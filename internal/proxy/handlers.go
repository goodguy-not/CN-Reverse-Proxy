package proxy

import (
	"io"
	"net"
	"time"
)

func handleHTTP(conn net.Conn, timeout time.Duration) {
	// Temporary response. HTTP header parsing will use this timeout later.
	const response = "HTTP/1.1 501 Not Implemented\r\n" +
		"Connection: close\r\n" +
		"Content-Length: 0\r\n\r\n"

	if err := conn.SetDeadline(time.Now().Add(timeout)); err != nil {
		return
	}
	if _, err := io.WriteString(conn, response); err != nil {
		return
	}

	// Send EOF to the client and drain pending bytes within the deadline.
	if tcpConn, ok := conn.(*net.TCPConn); ok && tcpConn.CloseWrite() == nil {
		_, _ = io.Copy(io.Discard, conn)
	}
}

func handleTCP(_ net.Conn) {
	// The receiver closes the connection when this handler returns.
	// SSH forwarding will be added in a later milestone.
}

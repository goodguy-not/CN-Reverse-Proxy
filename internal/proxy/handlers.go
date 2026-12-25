package proxy

import (
	"bufio"
	"errors"
	"io"
	"net"
	"time"

	"cn-reverse-proxy/internal/httpmsg"
	"cn-reverse-proxy/internal/router"
)

func handleHTTP(conn net.Conn, timeout time.Duration, routes *router.Router) {
	if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
		return
	}
	request, err := httpmsg.ReadRequest(bufio.NewReader(conn))
	status := "501 Not Implemented"
	if err == nil {
		if len(request.Headers.Values("Expect")) > 0 {
			// A client may be waiting for 100 Continue before sending the body.
			status = "417 Expectation Failed"
		} else {
			if err := conn.SetReadDeadline(time.Now().Add(timeout)); err != nil {
				return
			}
			_, err = io.Copy(io.Discard, request.Body)
			if err == nil {
				if _, routeErr := routes.Match(request); errors.Is(routeErr, router.ErrNoRoute) {
					status = "404 Not Found"
				}
			}
		}
	}

	switch {
	case err == nil, errors.Is(err, httpmsg.ErrUnsupported):
	case errors.Is(err, httpmsg.ErrUnsupportedVersion):
		status = "505 HTTP Version Not Supported"
	case errors.Is(err, httpmsg.ErrTimeout):
		status = "408 Request Timeout"
	case errors.Is(err, httpmsg.ErrHeaderTooLarge):
		status = "431 Request Header Fields Too Large"
	case errors.Is(err, httpmsg.ErrStartLineTooLarge):
		status = "414 URI Too Long"
	case errors.Is(err, httpmsg.ErrMalformed):
		status = "400 Bad Request"
	default:
		return // Clean EOF or an unusable connection.
	}

	if err := conn.SetWriteDeadline(time.Now().Add(timeout)); err != nil {
		return
	}
	if _, err := io.WriteString(conn, "HTTP/1.1 "+status+"\r\nConnection: close\r\nContent-Length: 0\r\n\r\n"); err != nil {
		return
	}

	// Give the client a chance to receive the response before the TCP socket
	// closes. This is a bounded discard, not another HTTP message read.
	if tcpConn, ok := conn.(*net.TCPConn); ok && tcpConn.CloseWrite() == nil {
		if err := conn.SetReadDeadline(time.Now().Add(250 * time.Millisecond)); err == nil {
			_, _ = io.CopyN(io.Discard, conn, 32*1024)
		}
	}
}

func handleTCP(_ net.Conn) {
	// The receiver closes the connection when this handler returns.
	// SSH forwarding will be added in a later milestone.
}

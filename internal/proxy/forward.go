package proxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"time"

	"cn-reverse-proxy/internal/httpmsg"
)

const (
	badGateway                = "502 Bad Gateway"
	maxInformationalResponses = 8
)

func (h *httpHandler) forward(ctx context.Context, client net.Conn, request *httpmsg.Request, destination string) string {
	upstream, err := h.dialer.DialContext(ctx, "tcp", destination)
	if err != nil {
		return badGateway
	}
	defer upstream.Close()
	stop := context.AfterFunc(ctx, func() { upstream.Close() })
	defer stop()

	if err := client.SetReadDeadline(time.Now().Add(h.bodyReadTimeout)); err != nil {
		return ""
	}
	if err := upstream.SetWriteDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return badGateway
	}

	outgoing := *request
	outgoing.Body = clientBodyReader{source: request.Body}
	if err := httpmsg.WriteRequest(upstream, &outgoing, destination, client.RemoteAddr()); err != nil {
		// Parser errors retain their client-side category through the encoder.
		// An upstream socket write error does not have the client body marker.
		if errors.Is(err, errClientBody) {
			if status := clientErrorStatus(err); status != "" {
				return status
			}
			return "400 Bad Request"
		}
		return badGateway
	}
	if err := client.SetReadDeadline(time.Time{}); err != nil {
		return ""
	}

	// Start a fresh upstream deadline for the response head and body.
	if err := upstream.SetDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return badGateway
	}
	response, err := readFinalResponse(bufio.NewReader(upstream), request.Method)
	if err != nil {
		return badGateway
	}
	if err := upstream.SetReadDeadline(time.Now().Add(h.upstreamIOTimeout)); err != nil {
		return badGateway
	}
	if err := client.SetWriteDeadline(time.Now().Add(h.downstreamWriteTimeout)); err != nil {
		return ""
	}
	writer := &downstreamWriter{destination: client}
	if err := httpmsg.WriteResponse(writer, response, request.Method); err != nil {
		if !writer.attempted {
			return badGateway
		}
		if ctx.Err() == nil {
			logRelayFailure(err)
		}
	}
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

type downstreamWriter struct {
	destination io.Writer
	attempted   bool
}

func (w *downstreamWriter) Write(p []byte) (int, error) {
	// Even a failed write with no bytes reported can leave the socket unusable.
	w.attempted = true
	return w.destination.Write(p)
}

func logRelayFailure(err error) {
	switch {
	case errors.Is(err, io.ErrUnexpectedEOF):
		log.Print("HTTP relay closed early: incomplete upstream body")
	case errors.Is(err, httpmsg.ErrTimeout):
		log.Print("HTTP relay closed early: upstream body read timed out")
	default:
		log.Print("HTTP relay closed early: invalid upstream body or downstream write failure")
	}
}

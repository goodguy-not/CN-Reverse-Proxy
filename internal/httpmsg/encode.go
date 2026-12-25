package httpmsg

import (
	"fmt"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

const proxyVia = "1.1 cn-reverse-proxy"

// WriteRequest writes a request for the selected upstream. Pass the original
// client connection's RemoteAddr as peer. This consumes the request body.
func WriteRequest(w io.Writer, request *Request, upstream string, peer net.Addr) error {
	if request == nil || !isToken(request.Method) {
		return fmt.Errorf("%w: invalid request method for encoding", ErrMalformed)
	}
	if err := validateVersion(request.Version); err != nil {
		return err
	}
	if request.Method == "CONNECT" || request.Framing.Kind == BodyCloseDelimited {
		return fmt.Errorf("%w: CONNECT or close-delimited request", ErrUnsupported)
	}
	if _, _, valid := splitOriginTarget(request.Target); !valid {
		return fmt.Errorf("%w: invalid origin-form target", ErrMalformed)
	}
	upstreamHost, port, err := net.SplitHostPort(upstream)
	if err != nil {
		return fmt.Errorf("%w: invalid upstream host:port", ErrMalformed)
	}
	if ip, err := netip.ParseAddr(upstreamHost); err == nil && ip.Zone() != "" {
		// An IPv6 zone only identifies an interface on this proxy.
		upstream = net.JoinHostPort(ip.WithZone("").String(), port)
	}
	if !validHost(upstream) {
		return fmt.Errorf("%w: invalid upstream host:port", ErrMalformed)
	}
	if !validHost(request.Host) {
		return fmt.Errorf("%w: invalid original Host", ErrMalformed)
	}
	tcpPeer, ok := peer.(*net.TCPAddr)
	if !ok || tcpPeer == nil {
		return fmt.Errorf("request encoding requires the client TCP peer address")
	}
	ip, ok := netip.AddrFromSlice(tcpPeer.IP)
	if !ok {
		return fmt.Errorf("request encoding requires a valid client IP address")
	}

	headers, err := sanitizeHeaders(request.Headers, true)
	if err != nil {
		return err
	}
	headers.add("Host", upstream)
	headers.add("X-Forwarded-For", ip.Unmap().String())
	headers.add("X-Forwarded-Host", request.Host)
	headers.add("X-Forwarded-Proto", "http")
	headers.add("Via", proxyVia)
	headers.add("Connection", "close")

	startLine := request.Method + " " + request.Target + " " + request.Version
	return writeMessage(w, startLine, headers, request.Framing, request.Body)
}

// WriteResponse writes a response using the original request method. The
// caller owns the writer and must close the connection after a final response
// or a write error. This consumes the response body when one is allowed.
func WriteResponse(w io.Writer, response *Response, requestMethod string) error {
	if response == nil || response.StatusCode < 100 || response.StatusCode > 599 ||
		!validFieldValue(response.ReasonPhrase) {
		return fmt.Errorf("%w: invalid status line for encoding", ErrMalformed)
	}
	if err := validateVersion(response.Version); err != nil {
		return err
	}
	status := response.StatusCode
	if status == 101 || requestMethod == "CONNECT" && status >= 200 && status < 300 {
		return fmt.Errorf("%w: protocol switch or CONNECT tunnel", ErrUnsupported)
	}

	headers, err := sanitizeHeaders(response.Headers, false)
	if err != nil {
		return err
	}
	headers.add("Via", proxyVia)
	if status >= 200 {
		headers.add("Connection", "close")
	}

	framing := response.Framing
	if responseHasNoBody(requestMethod, status) {
		if length := framing.DeclaredLength; length != nil &&
			status >= 200 && status != 204 && (requestMethod == "HEAD" || status == 304) {
			if *length < 0 {
				return fmt.Errorf("%w: negative declared response length", ErrMalformed)
			}
			headers.add("Content-Length", strconv.FormatInt(*length, 10))
		}
		framing = BodyFraming{Kind: BodyNone}
	}

	startLine := response.Version + " " + strconv.Itoa(status) + " " + response.ReasonPhrase
	return writeMessage(w, startLine, headers, framing, response.Body)
}

func writeMessage(w io.Writer, startLine string, headers Headers, framing BodyFraming, body io.Reader) error {
	if err := addBodyHeaders(&headers, framing, body); err != nil {
		return err
	}

	var head strings.Builder
	head.WriteString(startLine)
	head.WriteString("\r\n")
	for _, field := range headers {
		head.WriteString(field.Name)
		head.WriteByte(':')
		head.WriteString(field.Value)
		head.WriteString("\r\n")
	}
	head.WriteString("\r\n")
	if err := writeString(w, head.String()); err != nil {
		return fmt.Errorf("write HTTP head: %w", err)
	}
	if err := writeBody(w, framing, body); err != nil {
		return fmt.Errorf("write HTTP body: %w", err)
	}
	return nil
}

package httpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"net"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestWriteRequestRewritesHeadersAndRoundTripsBinaryBody(t *testing.T) {
	payload := []byte{0, '\n', '\r', 0xff, 0x80, 'z'}
	wire := []byte("POST /files/a%2Fb?sort=%2b HTTP/1.1\r\n" +
		"Host: ALPHA.test:8080\r\n" +
		"Connection: Keep-Alive, x-Private, cOnTeNt-LeNgTh\r\n" +
		"cOnNeCtIoN: hOsT, X-Remove\r\n" +
		"X-Private: temporary\r\nX-Remove: temporary\r\n" +
		"Proxy-Connection: keep-alive\r\nKeep-Alive: timeout=5\r\nTE: trailers\r\nTrailer: X-Extra\r\n" +
		"Proxy-Authorization: Basic discarded\r\nProxy-Authenticate: Basic\r\n" +
		"Forwarded: for=192.0.2.1\r\nX-Forwarded-For: 192.0.2.1\r\nX-Forwarded-Host: other.test\r\n" +
		"X-Forwarded-Proto: https\r\nX-Forwarded-Port: 443\r\nX-Real-IP: 192.0.2.1\r\n" +
		"Content-Type: application/octet-stream\r\nX-Tag:\tfirst  value \t\r\nx-tag: second\r\n" +
		"Via: 1.1 edge\r\nContent-Length: 6, 006\r\n\r\n")
	wire = append(wire, payload...)

	request, err := ReadRequest(bufio.NewReader(bytes.NewReader(wire)))
	if err != nil {
		t.Fatal(err)
	}
	savedHeaders := slices.Clone(request.Headers)
	var output bytes.Buffer
	peer := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 42), Port: 5555}
	if err := WriteRequest(&output, request, "backend:3000", peer); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(output.Bytes(), []byte("POST /files/a%2Fb?sort=%2b HTTP/1.1\r\n")) {
		t.Errorf("incorrect request line: %q", output.Bytes())
	}

	encoded, err := ReadRequest(bufio.NewReader(&output))
	if err != nil {
		t.Fatal(err)
	}
	if encoded.Target != request.Target || encoded.Path != request.Path || encoded.Query != request.Query {
		t.Errorf("request target changed: %+v", encoded)
	}
	if request.Host != "ALPHA.test:8080" || !reflect.DeepEqual(request.Headers, savedHeaders) {
		t.Error("encoding mutated the source request head")
	}
	requireHeader(t, encoded.Headers, "Host", "backend:3000")
	requireHeader(t, encoded.Headers, "X-Forwarded-For", "192.0.2.42")
	requireHeader(t, encoded.Headers, "X-Forwarded-Host", "ALPHA.test:8080")
	requireHeader(t, encoded.Headers, "X-Forwarded-Proto", "http")
	requireHeader(t, encoded.Headers, "Via", "1.1 edge", proxyVia)
	requireHeader(t, encoded.Headers, "Connection", "close")
	requireHeader(t, encoded.Headers, "Content-Type", "application/octet-stream")
	requireHeader(t, encoded.Headers, "X-Tag", "first  value", "second")
	requireHeader(t, encoded.Headers, "Content-Length", "6")
	for _, name := range []string{
		"X-Private", "X-Remove", "Proxy-Connection", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding",
		"Proxy-Authorization", "Proxy-Authenticate", "Forwarded", "X-Forwarded-Port", "X-Real-IP",
	} {
		requireHeader(t, encoded.Headers, name)
	}
	requireBody(t, encoded.Body, payload)
}

func TestWriteRequestReencodesChunkedBody(t *testing.T) {
	payload := bytes.Repeat([]byte{0, '\r', '\n', 0xff}, 5000)
	head := "POST /echo HTTP/1.1\r\nHost: alpha.test\r\nTransfer-Encoding: chunked\r\n" +
		"Connection: transfer-encoding\r\nTrailer: X-Extra\r\n\r\n"
	wire := append([]byte(head), fmt.Sprintf("%x;source=old\r\n", len(payload))...)
	wire = append(wire, payload...)
	wire = append(wire, "\r\n0\r\nX-Extra: discarded\r\n\r\n"...)
	request, err := ReadRequest(bufio.NewReader(bytes.NewReader(wire)))
	if err != nil {
		t.Fatal(err)
	}

	var output bytes.Buffer
	peer := &net.TCPAddr{IP: net.ParseIP("2001:db8::5"), Port: 5555}
	if err := WriteRequest(&output, request, "frontend1:3000", peer); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasSuffix(output.Bytes(), []byte("0\r\n\r\n")) ||
		bytes.Contains(output.Bytes(), []byte("source=old")) || bytes.Contains(output.Bytes(), []byte("X-Extra")) {
		t.Error("encoded chunk framing retained input extensions or trailers, or omitted the terminator")
	}

	encoded, err := ReadRequest(bufio.NewReader(&output))
	if err != nil {
		t.Fatal(err)
	}
	requireHeader(t, encoded.Headers, "Transfer-Encoding", "chunked")
	requireHeader(t, encoded.Headers, "Content-Length")
	requireHeader(t, encoded.Headers, "X-Forwarded-For", "2001:db8::5")
	requireBody(t, encoded.Body, payload)
}

func TestWriteBodylessRequest(t *testing.T) {
	request, err := ReadRequest(bufio.NewReader(strings.NewReader(getRequest)))
	if err != nil {
		t.Fatal(err)
	}
	request.Body = unreadableBody{}
	var output bytes.Buffer
	peer := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 42)}
	if err := WriteRequest(&output, request, "[fe80::1%eth0]:3000", peer); err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(&output)
	encoded, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	requireHeader(t, encoded.Headers, "Host", "[fe80::1]:3000")
	requireHeader(t, encoded.Headers, "Content-Length")
	requireHeader(t, encoded.Headers, "Transfer-Encoding")
	requireBody(t, encoded.Body, nil)
	requireBody(t, r, nil)
}

func TestWriteRequestRejectsInvalidConnectionOptions(t *testing.T) {
	wire := "GET / HTTP/1.1\r\nHost: alpha.test\r\nConnection: close\r\nConnection: not a token\r\n\r\n"
	request, err := ReadRequest(bufio.NewReader(strings.NewReader(wire)))
	if err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	peer := &net.TCPAddr{IP: net.IPv4(192, 0, 2, 42)}
	if err := WriteRequest(&output, request, "backend:3000", peer); !errors.Is(err, ErrMalformed) || output.Len() != 0 {
		t.Errorf("WriteRequest error = %v, wrote %d bytes; want validation failure before writing", err, output.Len())
	}
}

func requireHeader(t *testing.T, headers Headers, name string, want ...string) {
	t.Helper()
	if got := headers.Values(name); !slices.Equal(got, want) {
		t.Errorf("%s = %q, want %q", name, got, want)
	}
}

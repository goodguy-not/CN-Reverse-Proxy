package httpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

const postHead = "POST /echo HTTP/1.1\r\nHost: alpha.test\r\n"
const chunkedHead = postHead + "Transfer-Encoding: chunked\r\n\r\n"

func TestRejectsInvalidFramingHeaders(t *testing.T) {
	tests := []struct {
		name   string
		fields string
		want   error
	}{
		{"negative length", "Content-Length: -1\r\n", ErrMalformed},
		{"signed length", "Content-Length: +1\r\n", ErrMalformed},
		{"non-numeric length", "Content-Length: 1x\r\n", ErrMalformed},
		{"overflowing length", "Content-Length: 9223372036854775808\r\n", ErrMalformed},
		{"empty length", "Content-Length:\r\n", ErrMalformed},
		{"conflicting lengths", "Content-Length: 3\r\nContent-Length: 4\r\n", ErrMalformed},
		{"conflicting length list", "Content-Length: 3, 4\r\n", ErrMalformed},
		{"empty member in length list", "Content-Length: 3,\r\n", ErrMalformed},
		{"length and coding", "Content-Length: 3\r\nTransfer-Encoding: chunked\r\n", ErrMalformed},
		{"unsupported coding", "Transfer-Encoding: gzip, chunked\r\n", ErrUnsupported},
		{"repeated chunked coding", "Transfer-Encoding: chunked\r\nTransfer-Encoding: chunked\r\n", ErrMalformed},
		{"chunked is not final", "Transfer-Encoding: chunked, gzip\r\n", ErrMalformed},
		{"empty coding", "Transfer-Encoding: \r\n", ErrMalformed},
		{"chunked parameters", "Transfer-Encoding: chunked; x=y\r\n", ErrMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(postHead + tt.fields + "\r\n"))
			_, err := ReadRequest(r)
			if !errors.Is(err, tt.want) {
				t.Errorf("ReadRequest() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestFixedBodyIncomplete(t *testing.T) {
	r := bufio.NewReader(strings.NewReader(postHead + "Content-Length: 5\r\n\r\nabc"))
	request, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(request.Body)
	if string(body) != "abc" || !errors.Is(err, io.ErrUnexpectedEOF) || !errors.Is(err, ErrMalformed) {
		t.Errorf("body = %q, %v; want partial data and an incomplete-message error", body, err)
	}
}

func TestReadChunkedBinaryWithExtensionsAndTrailers(t *testing.T) {
	payload := []byte{0, '\r', '\n', 0xff, 'b'}
	wire := []byte(postHead + "Transfer-Encoding: ChUnKeD\r\n\r\n")
	wire = append(wire, "3 \t; note = \"a\\\"b; c\"; flag\r\n"...)
	wire = append(wire, payload[:3]...)
	wire = append(wire, "\r\n2;x=y\r\n"...)
	wire = append(wire, payload[3:]...)
	wire = append(wire, "\r\n00;done\r\nX-Trailer: ok\r\n\r\n"...)
	wire = append(wire, getRequest...)

	r := bufio.NewReaderSize(fragmentReader{source: bytes.NewReader(wire), size: 1}, 16)
	request, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if request.Framing.Kind != BodyChunked {
		t.Errorf("framing = %+v, want chunked", request.Framing)
	}
	requireBody(t, request.Body, payload)
	if got := request.Headers.Values("X-Trailer"); len(got) != 0 {
		t.Errorf("trailer was merged into the initial headers: %q", got)
	}

	next, err := ReadRequest(r)
	if err != nil || next.Method != "GET" {
		t.Fatalf("request after chunked body = %+v, %v", next, err)
	}
}

func TestReadChunkedBodyRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		wire string
		want error
	}{
		{"non-hex size", "q\r\n", ErrMalformed},
		{"overflowing size", "8000000000000000\r\n", ErrMalformed},
		{"invalid extension", "1;x=\"unterminated\r\n", ErrMalformed},
		{"missing extension name", "1;\r\n", ErrMalformed},
		{"missing data CRLF", "1\r\naXX0\r\n\r\n", ErrMalformed},
		{"malformed trailer", "0\r\nBad Trailer: x\r\n\r\n", ErrMalformed},
		{"partial size line", "3\r", io.ErrUnexpectedEOF},
		{"partial chunk data", "3\r\nab", io.ErrUnexpectedEOF},
		{"partial data delimiter", "1\r\na\r", io.ErrUnexpectedEOF},
		{"missing zero chunk", "1\r\na\r\n", io.ErrUnexpectedEOF},
		{"missing end of trailers", "0\r\nX: y\r\n", io.ErrUnexpectedEOF},
		{"oversized size line", "1;" + strings.Repeat("x", maxChunkLineBytes) + "\r\n", ErrMalformed},
		{"oversized trailers", "0\r\n" + strings.Repeat("X: y\r\n", maxTrailerBytes/6+1) + "\r\n", ErrHeaderTooLarge},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(chunkedHead + tt.wire))
			request, err := ReadRequest(r)
			if err != nil {
				t.Fatal(err)
			}
			_, err = io.ReadAll(request.Body)
			if !errors.Is(err, tt.want) {
				t.Errorf("read body error = %v, want %v", err, tt.want)
			}
		})
	}
}

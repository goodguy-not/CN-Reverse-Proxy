package httpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

const getRequest = "GET / HTTP/1.1\r\nHost: alpha.test\r\n\r\n"

func TestReadRequestGET(t *testing.T) {
	wire := "GET /a%2fb?x=%20?y=1 HTTP/1.1\r\n" +
		"hOsT: Alpha.Test:8080\r\n" +
		"X-Tag:\tfirst  value \t\r\n" +
		"x-tag: second\r\n\r\n"
	r := bufio.NewReaderSize(fragmentReader{source: strings.NewReader(wire), size: 2}, 16)
	request, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if request.Method != "GET" || request.Version != "HTTP/1.1" ||
		request.Target != "/a%2fb?x=%20?y=1" || request.Path != "/a%2fb" ||
		request.Query != "x=%20?y=1" || request.Host != "Alpha.Test:8080" {
		t.Errorf("unexpected request fields: %+v", request)
	}
	if got := request.Headers.Values("X-TAG"); !reflect.DeepEqual(got, []string{"first  value", "second"}) {
		t.Errorf("X-Tag values = %q", got)
	}
	if got := request.Headers[1]; got != (HeaderField{Name: "X-Tag", Value: "\tfirst  value \t"}) {
		t.Errorf("original field = %+v", got)
	}
	if request.Framing.Kind != BodyNone {
		t.Errorf("framing = %+v, want no body", request.Framing)
	}
	requireBody(t, request.Body, nil)
}

func TestReadRequestFixedBinaryAndNextRequest(t *testing.T) {
	payload := []byte{0, '\n', '\r', 0xff, 0x80, 'z'}
	wire := []byte("POST /echo HTTP/1.1\r\nHost: [::1]:8080\r\nContent-Length: 6, 006\r\ncontent-length: 6\r\n\r\n")
	wire = append(wire, payload...)
	wire = append(wire, getRequest...)

	r := bufio.NewReader(bytes.NewReader(wire))
	request, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if request.Method != "POST" || request.Host != "[::1]:8080" ||
		request.Framing != (BodyFraming{Kind: BodyContentLength, ContentLength: 6}) {
		t.Errorf("unexpected POST request fields: %+v", request)
	}
	requireBody(t, request.Body, payload)

	next, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	if next.Method != "GET" || next.Target != "/" {
		t.Errorf("unexpected next request: %+v", next)
	}
}

func TestReadRequestUnframedBodyLeavesStreamUntouched(t *testing.T) {
	r := bufio.NewReader(strings.NewReader(getRequest + getRequest))
	request, err := ReadRequest(r)
	if err != nil {
		t.Fatal(err)
	}
	requireBody(t, request.Body, nil)
	if _, err := ReadRequest(r); err != nil {
		t.Fatalf("read request after bodyless message: %v", err)
	}
	if _, err := ReadRequest(r); err != io.EOF {
		t.Errorf("read at end of stream = %v, want EOF", err)
	}
}

func TestReadRequestRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name string
		wire string
		want error
	}{
		{"missing target", "GET HTTP/1.1\r\n", ErrMalformed},
		{"invalid method", "G@T / HTTP/1.1\r\n", ErrMalformed},
		{"extra spaces", "GET  / HTTP/1.1\r\n", ErrMalformed},
		{"invalid escape", "GET /%xy HTTP/1.1\r\n", ErrMalformed},
		{"fragment", "GET /#x HTTP/1.1\r\n", ErrMalformed},
		{"bare LF", "GET / HTTP/1.1\n", ErrMalformed},
		{"malformed version", "GET / HTTP/1.X\r\n", ErrMalformed},
		{"unsupported version", "GET / HTTP/1.0\r\n", ErrUnsupportedVersion},
		{"absolute-form target", "GET http://alpha.test/ HTTP/1.1\r\n", ErrUnsupported},
		{"asterisk-form target", "OPTIONS * HTTP/1.1\r\n", ErrUnsupported},
		{"CONNECT", "CONNECT alpha.test:443 HTTP/1.1\r\n", ErrUnsupported},
		{"missing Host", "GET / HTTP/1.1\r\n\r\n", ErrMalformed},
		{"repeated Host", "GET / HTTP/1.1\r\nHost: alpha.test\r\nhost: alpha.test\r\n\r\n", ErrMalformed},
		{"multiple hosts", "GET / HTTP/1.1\r\nHost: alpha.test,beta.test\r\n\r\n", ErrMalformed},
		{"empty Host", "GET / HTTP/1.1\r\nHost: \t\r\n\r\n", ErrMalformed},
		{"invalid Host port", "GET / HTTP/1.1\r\nHost: alpha.test:65536\r\n\r\n", ErrMalformed},
		{"invalid IPv4 Host", "GET / HTTP/1.1\r\nHost: 999.0.0.1\r\n\r\n", ErrMalformed},
		{"space before colon", "GET / HTTP/1.1\r\nHost : alpha.test\r\n\r\n", ErrMalformed},
		{"folded field", "GET / HTTP/1.1\r\nHost: alpha.test\r\n \tcontinued\r\n\r\n", ErrMalformed},
		{"missing colon", "GET / HTTP/1.1\r\nHost: alpha.test\r\nBadHeader\r\n\r\n", ErrMalformed},
		{"control in field", "GET / HTTP/1.1\r\nHost: alpha.test\r\nX-Test: a\x00b\r\n\r\n", ErrMalformed},
		{"upgrade", "GET / HTTP/1.1\r\nHost: alpha.test\r\nConnection: keep-alive, Upgrade\r\nUpgrade: websocket\r\n\r\n", ErrUnsupported},
		{"partial request line", "GET / HTTP/1.1\r", io.ErrUnexpectedEOF},
		{"missing header terminator", "GET / HTTP/1.1\r\nHost: alpha.test\r\n", io.ErrUnexpectedEOF},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadRequest(bufio.NewReader(strings.NewReader(tt.wire)))
			if !errors.Is(err, tt.want) {
				t.Errorf("ReadRequest() error = %v, want %v", err, tt.want)
			}
		})
	}
}

func TestRequestHeadLimits(t *testing.T) {
	const head = "GET / HTTP/1.1\r\nHost: alpha.test\r\n"
	tests := []struct {
		name string
		wire string
		want error
	}{
		{"start line", "GET /" + strings.Repeat("a", maxStartLineBytes) + " HTTP/1.1\r\n", ErrStartLineTooLarge},
		{"field line", head + "X: " + strings.Repeat("x", maxHeaderLineBytes) + "\r\n\r\n", ErrHeaderTooLarge},
		{"whole section", head + strings.Repeat("X: y\r\n", maxHeaderBytes/6+1) + "\r\n", ErrHeaderTooLarge},
		{"field line at limit", head + "X: " + strings.Repeat("x", maxHeaderLineBytes-5) + "\r\n\r\n", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ReadRequest(bufio.NewReader(strings.NewReader(tt.wire)))
			if !errors.Is(err, tt.want) {
				t.Errorf("ReadRequest() error = %v, want %v", err, tt.want)
			}
		})
	}
}

type fragmentReader struct {
	source io.Reader
	size   int
}

func (r fragmentReader) Read(p []byte) (int, error) {
	return r.source.Read(p[:min(len(p), r.size)])
}

func requireBody(t *testing.T, body io.Reader, want []byte) {
	t.Helper()
	got, err := io.ReadAll(body)
	if err != nil || !bytes.Equal(got, want) {
		t.Fatalf("body = %q, %v; want %q", got, err, want)
	}
}

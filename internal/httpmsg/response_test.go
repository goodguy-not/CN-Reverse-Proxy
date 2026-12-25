package httpmsg

import (
	"bufio"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestReadResponseWithLengthAndRepeatedFields(t *testing.T) {
	wire := "HTTP/1.1 200 Custom status\r\n" +
		"Content-Length: 4\r\nSet-Cookie: a=1\r\nset-cookie: b=2\r\n\r\nbody" +
		"HTTP/1.1 204 No Content\r\n\r\n"
	r := bufio.NewReader(strings.NewReader(wire))

	response, err := ReadResponse(r, "GET")
	if err != nil {
		t.Fatal(err)
	}
	if response.Version != "HTTP/1.1" || response.StatusCode != 200 || response.ReasonPhrase != "Custom status" ||
		response.Framing != (BodyFraming{Kind: BodyContentLength, ContentLength: 4}) {
		t.Errorf("unexpected response fields: %+v", response)
	}
	if got := response.Headers.Values("SET-cookie"); !reflect.DeepEqual(got, []string{"a=1", "b=2"}) {
		t.Errorf("Set-Cookie values = %q", got)
	}
	requireBody(t, response.Body, []byte("body"))

	next, err := ReadResponse(r, "GET")
	if err != nil || next.StatusCode != 204 {
		t.Errorf("response after fixed-length body = %+v, %v", next, err)
	}
}

func TestReadResponseStreamingFraming(t *testing.T) {
	tests := []struct {
		name string
		wire string
		kind BodyKind
		body string
	}{
		{"chunked", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nhey\r\n0\r\n\r\n", BodyChunked, "hey"},
		{"close-delimited", "HTTP/1.1 200 OK\r\nConnection: close\r\n\r\na\x00\xffz", BodyCloseDelimited, "a\x00\xffz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(tt.wire))
			response, err := ReadResponse(r, "GET")
			if err != nil {
				t.Fatal(err)
			}
			if response.Framing.Kind != tt.kind {
				t.Errorf("framing = %+v, want kind %v", response.Framing, tt.kind)
			}
			requireBody(t, response.Body, []byte(tt.body))
		})
	}
}

func TestReadBodylessResponseLeavesNextMessage(t *testing.T) {
	tests := []struct {
		name   string
		method string
		code   int
		first  string
	}{
		{"HEAD", "HEAD", 200, "HTTP/1.1 200 OK\r\nContent-Length: 42\r\n\r\n"},
		{"informational", "GET", 100, "HTTP/1.1 100 Continue\r\n\r\n"},
		{"204", "GET", 204, "HTTP/1.1 204 \r\n\r\n"},
		{"304", "GET", 304, "HTTP/1.1 304 Not Modified\r\nTransfer-Encoding: chunked\r\n\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wire := tt.first + "HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nend"
			r := bufio.NewReader(strings.NewReader(wire))
			first, err := ReadResponse(r, tt.method)
			if err != nil {
				t.Fatal(err)
			}
			if first.StatusCode != tt.code || first.Framing.Kind != BodyNone {
				t.Errorf("first response = %+v, want status %d and no body", first, tt.code)
			}
			requireBody(t, first.Body, nil)

			nextMethod := "GET"
			if tt.code < 200 {
				nextMethod = tt.method
			}
			next, err := ReadResponse(r, nextMethod)
			if err != nil {
				t.Fatal(err)
			}
			if next.StatusCode != 200 {
				t.Errorf("next response status = %d, want 200", next.StatusCode)
			}
			requireBody(t, next.Body, []byte("end"))
		})
	}
}

func TestReadSwitchingProtocolsLeavesProtocolBytes(t *testing.T) {
	wire := "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: example\r\n\r\nupgraded"
	r := bufio.NewReader(strings.NewReader(wire))
	response, err := ReadResponse(r, "GET")
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 101 || response.Framing.Kind != BodyNone {
		t.Errorf("unexpected switching protocols response: %+v", response)
	}
	requireBody(t, response.Body, nil)
	requireBody(t, r, []byte("upgraded"))
}

func TestReadResponseRejectsInvalidInput(t *testing.T) {
	tests := []struct {
		name   string
		method string
		wire   string
		want   error
	}{
		{"invalid status code", "GET", "HTTP/1.1 700 Invalid\r\n\r\n", ErrMalformed},
		{"invalid status line", "GET", "HTTP/1.1 20x Invalid\r\n\r\n", ErrMalformed},
		{"invalid reason phrase", "GET", "HTTP/1.1 200 Bad\x00phrase\r\n\r\n", ErrMalformed},
		{"unsupported version", "GET", "HTTP/1.0 200 OK\r\n\r\n", ErrUnsupportedVersion},
		{"CONNECT tunnel", "CONNECT", "HTTP/1.1 200 Connection Established\r\n\r\n", ErrUnsupported},
		{"ambiguous framing", "GET", "HTTP/1.1 200 OK\r\nContent-Length: 1\r\nTransfer-Encoding: chunked\r\n\r\n", ErrMalformed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := bufio.NewReader(strings.NewReader(tt.wire))
			_, err := ReadResponse(r, tt.method)
			if !errors.Is(err, tt.want) {
				t.Errorf("ReadResponse() error = %v, want %v", err, tt.want)
			}
		})
	}
}

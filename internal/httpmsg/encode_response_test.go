package httpmsg

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestWriteResponseRoundTripsFixedLengthAndRepeatedCookies(t *testing.T) {
	wire := "HTTP/1.1 203 Custom Status\r\nContent-Length: 3, 003\r\n" +
		"Connection: X-Private, content-length\r\nConnection: X-Second\r\n" +
		"X-Private: temporary\r\nX-Second: temporary\r\nKeep-Alive: timeout=5\r\n" +
		"Proxy-Authenticate: Basic\r\nUpgrade: example\r\n" +
		"Set-Cookie: a=1\r\nset-cookie: b=2\r\nContent-Type: text/plain\r\nVia: 1.1 edge\r\n\r\nok!"
	response := parseEncodingResponse(t, wire, "GET")
	var output bytes.Buffer
	if err := WriteResponse(&output, response, "GET"); err != nil {
		t.Fatal(err)
	}
	if !bytes.HasPrefix(output.Bytes(), []byte("HTTP/1.1 203 Custom Status\r\n")) {
		t.Errorf("incorrect status line: %q", output.Bytes())
	}

	encoded := parseEncodingResponse(t, output.String(), "GET")
	requireHeader(t, encoded.Headers, "Set-Cookie", "a=1", "b=2")
	requireHeader(t, encoded.Headers, "Content-Type", "text/plain")
	requireHeader(t, encoded.Headers, "Via", "1.1 edge", proxyVia)
	requireHeader(t, encoded.Headers, "Connection", "close")
	requireHeader(t, encoded.Headers, "Content-Length", "3")
	for _, name := range []string{"X-Private", "X-Second", "Keep-Alive", "Proxy-Authenticate", "Upgrade", "Transfer-Encoding"} {
		requireHeader(t, encoded.Headers, name)
	}
	requireBody(t, encoded.Body, []byte("ok!"))
}

func TestWriteResponseStreamingFraming(t *testing.T) {
	tests := []struct {
		name   string
		source string
		kind   BodyKind
		body   string
	}{
		{"chunked", "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n3\r\nabc\r\n0\r\n\r\n", BodyChunked, "abc"},
		{"close-delimited", "HTTP/1.1 200 OK\r\n\r\na\x00\xffz", BodyCloseDelimited, "a\x00\xffz"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := parseEncodingResponse(t, tt.source, "GET")
			response.Headers = append(response.Headers, HeaderField{Name: "Content-Length", Value: " 99"})
			var output bytes.Buffer
			if err := WriteResponse(&output, response, "GET"); err != nil {
				t.Fatal(err)
			}
			encoded := parseEncodingResponse(t, output.String(), "GET")
			if encoded.Framing.Kind != tt.kind {
				t.Errorf("framing = %+v, want kind %v", encoded.Framing, tt.kind)
			}
			requireHeader(t, encoded.Headers, "Content-Length")
			if tt.kind == BodyChunked {
				requireHeader(t, encoded.Headers, "Transfer-Encoding", "chunked")
			} else {
				requireHeader(t, encoded.Headers, "Transfer-Encoding")
			}
			requireHeader(t, encoded.Headers, "Connection", "close")
			requireBody(t, encoded.Body, []byte(tt.body))
		})
	}
}

func TestWriteBodylessResponse(t *testing.T) {
	tests := []struct {
		name, method, head string
		final              bool
		wantLength         []string
	}{
		{"HEAD", "HEAD", "HTTP/1.1 200 OK\r\nContent-Length: 42, 042\r\n\r\n", true, []string{"42"}},
		{"304", "GET", "HTTP/1.1 304 Not Modified\r\nContent-Length: 0\r\n\r\n", true, []string{"0"}},
		{"204", "HEAD", "HTTP/1.1 204 No Content\r\nContent-Length: 42\r\n\r\n", true, nil},
		{"informational length", "HEAD", "HTTP/1.1 100 Continue\r\nContent-Length: 42\r\n\r\n", false, nil},
		{"informational coding", "GET", "HTTP/1.1 103 Early Hints\r\nTransfer-Encoding: chunked\r\n\r\n", false, nil},
		{"HEAD without length", "HEAD", "HTTP/1.1 200 OK\r\n\r\n", true, nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			response := parseEncodingResponse(t, tt.head, tt.method)
			response.Body = unreadableBody{}
			var output bytes.Buffer
			if err := WriteResponse(&output, response, tt.method); err != nil {
				t.Fatal(err)
			}

			r := bufio.NewReader(&output)
			encoded, err := ReadResponse(r, tt.method)
			if err != nil {
				t.Fatal(err)
			}
			requireHeader(t, encoded.Headers, "Content-Length", tt.wantLength...)
			requireHeader(t, encoded.Headers, "Transfer-Encoding")
			if tt.final {
				requireHeader(t, encoded.Headers, "Connection", "close")
			} else {
				requireHeader(t, encoded.Headers, "Connection")
			}
			if encoded.Framing.Kind != BodyNone {
				t.Errorf("framing = %+v, want BodyNone", encoded.Framing)
			}
			requireBody(t, encoded.Body, nil)
			requireBody(t, r, nil)
		})
	}
}

func TestWriteResponseRejectsInvalidConnectionOption(t *testing.T) {
	response := parseEncodingResponse(t, "HTTP/1.1 204 No Content\r\nConnection: not a token\r\n\r\n", "GET")
	var output bytes.Buffer
	if err := WriteResponse(&output, response, "GET"); !errors.Is(err, ErrMalformed) || output.Len() != 0 {
		t.Errorf("WriteResponse error = %v, wrote %d bytes; want validation failure before writing", err, output.Len())
	}
}

func TestWriteFixedLengthDoesNotConsumeExtraBytes(t *testing.T) {
	response := parseEncodingResponse(t, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok", "GET")
	source := strings.NewReader("okfollowing")
	response.Body = source
	var output bytes.Buffer
	if err := WriteResponse(&output, response, "GET"); err != nil {
		t.Fatal(err)
	}
	encoded := parseEncodingResponse(t, output.String(), "GET")
	requireBody(t, encoded.Body, []byte("ok"))
	requireBody(t, source, []byte("following"))
}

func TestWriteResponseBodyErrorsAndWriterErrors(t *testing.T) {
	t.Run("incomplete fixed body", func(t *testing.T) {
		response := parseEncodingResponse(t, "HTTP/1.1 200 OK\r\nContent-Length: 5\r\n\r\nab", "GET")
		if err := WriteResponse(io.Discard, response, "GET"); !errors.Is(err, io.ErrUnexpectedEOF) {
			t.Errorf("WriteResponse error = %v, want unexpected EOF", err)
		}
	})
	t.Run("incomplete chunked body", func(t *testing.T) {
		response := parseEncodingResponse(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\n\r\n1\r\na\r\n", "GET")
		var output bytes.Buffer
		err := WriteResponse(&output, response, "GET")
		if !errors.Is(err, io.ErrUnexpectedEOF) || bytes.HasSuffix(output.Bytes(), []byte("0\r\n\r\n")) {
			t.Errorf("WriteResponse error = %v, last bytes = %q; want unexpected EOF and no terminal chunk", err, output.Bytes())
		}
	})
	for _, stage := range []struct {
		name            string
		allowedWrites   int
		underlyingError error
	}{
		{"header write fails", 0, errors.New("header writer failed")},
		{"body write fails", 1, errors.New("body writer failed")},
		{"short write", 0, nil},
	} {
		t.Run(stage.name, func(t *testing.T) {
			response := parseEncodingResponse(t, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok", "GET")
			writer := &failingEncoderWriter{remaining: stage.allowedWrites, err: stage.underlyingError}
			want := stage.underlyingError
			if want == nil {
				want = io.ErrShortWrite
			}
			if err := WriteResponse(writer, response, "GET"); !errors.Is(err, want) {
				t.Errorf("WriteResponse error = %v, want %v", err, want)
			}
		})
	}
}

func parseEncodingResponse(t *testing.T, wire, method string) *Response {
	t.Helper()
	response, err := ReadResponse(bufio.NewReader(strings.NewReader(wire)), method)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

type unreadableBody struct{}

func (unreadableBody) Read([]byte) (int, error) {
	return 0, errors.New("bodyless response attempted to read a body")
}

type failingEncoderWriter struct {
	remaining int
	err       error
}

func (w *failingEncoderWriter) Write(p []byte) (int, error) {
	if w.remaining == 0 {
		return 0, w.err
	}
	w.remaining--
	return len(p), nil
}

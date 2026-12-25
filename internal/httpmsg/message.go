// Package httpmsg parses and encodes HTTP/1.1 messages over byte streams.
package httpmsg

import (
	"io"
	"strings"
)

// HeaderField preserves the field name and the exact bytes after its colon.
type HeaderField struct {
	Name  string
	Value string
}

// Headers preserves field order and repeated fields.
type Headers []HeaderField

// Values returns case-insensitive matches in wire order, with surrounding HTTP
// whitespace removed. Each field still has a separate value.
func (h Headers) Values(name string) []string {
	var values []string
	for _, field := range h {
		if strings.EqualFold(field.Name, name) {
			values = append(values, strings.Trim(field.Value, " \t"))
		}
	}
	return values
}

type BodyKind uint8

const (
	BodyNone BodyKind = iota
	BodyContentLength
	BodyChunked
	BodyCloseDelimited
)

type BodyFraming struct {
	Kind           BodyKind
	ContentLength  int64  // The wire length when Kind is BodyContentLength.
	DeclaredLength *int64 // An optional length announced by a bodyless response.
}

// Request contains the parsed head and a body reader backed by the input stream.
type Request struct {
	Method  string
	Target  string
	Path    string
	Query   string // The original query without its leading question mark.
	Version string
	Host    string
	Headers Headers
	Framing BodyFraming
	Body    io.Reader
}

// Response contains the parsed head and a body reader backed by the input stream.
type Response struct {
	Version      string
	StatusCode   int
	ReasonPhrase string
	Headers      Headers
	Framing      BodyFraming
	Body         io.Reader
}

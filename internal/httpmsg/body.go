package httpmsg

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// frameBody validates framing fields before applying response status and method
// rules. A bodyless response leaves even the first byte after its headers unread.
func frameBody(r *bufio.Reader, headers Headers, fallback BodyKind, bodyless bool) (BodyFraming, io.Reader, error) {
	framing := BodyFraming{Kind: fallback}
	lengths := headers.Values("Content-Length")
	encodings := headers.Values("Transfer-Encoding")

	switch {
	case len(lengths) > 0 && len(encodings) > 0:
		return BodyFraming{}, nil, fmt.Errorf("%w: Content-Length with Transfer-Encoding", ErrMalformed)
	case len(encodings) > 0:
		if err := validateTransferEncoding(encodings); err != nil {
			return BodyFraming{}, nil, err
		}
		framing.Kind = BodyChunked
	case len(lengths) > 0:
		length, err := parseContentLength(lengths)
		if err != nil {
			return BodyFraming{}, nil, err
		}
		framing = BodyFraming{Kind: BodyContentLength, ContentLength: length}
	}

	if bodyless {
		empty := BodyFraming{Kind: BodyNone}
		if framing.Kind == BodyContentLength {
			empty.DeclaredLength = &framing.ContentLength
		}
		return empty, io.LimitReader(r, 0), nil
	}
	switch framing.Kind {
	case BodyContentLength:
		return framing, &fixedBody{source: r, remaining: framing.ContentLength}, nil
	case BodyChunked:
		return framing, &chunkedBody{source: r}, nil
	case BodyCloseDelimited:
		return framing, closeBody{source: r}, nil
	default:
		return framing, io.LimitReader(r, 0), nil
	}
}

func parseContentLength(values []string) (int64, error) {
	length := int64(-1)
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			item = strings.Trim(item, " \t")
			n, err := strconv.ParseInt(item, 10, 64)
			if !isDecimal(item) || err != nil {
				return 0, fmt.Errorf("%w: invalid Content-Length", ErrMalformed)
			}
			if length >= 0 && length != n {
				return 0, fmt.Errorf("%w: conflicting Content-Length values", ErrMalformed)
			}
			length = n
		}
	}
	return length, nil
}

func validateTransferEncoding(values []string) error {
	var chunked bool
	for _, value := range values {
		for _, item := range strings.Split(value, ",") {
			name, _, hasParameters := strings.Cut(item, ";")
			name = strings.Trim(name, " \t")
			if !isToken(name) || chunked {
				return fmt.Errorf("%w: invalid Transfer-Encoding or coding after chunked", ErrMalformed)
			}
			if !strings.EqualFold(name, "chunked") {
				return fmt.Errorf("%w: only chunked transfer coding is supported", ErrUnsupported)
			}
			if hasParameters {
				return fmt.Errorf("%w: chunked transfer coding cannot take parameters", ErrMalformed)
			}
			chunked = true
		}
	}
	return nil
}

type fixedBody struct {
	source    *bufio.Reader
	remaining int64
	err       error
}

func (b *fixedBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if b.remaining == 0 {
		return 0, io.EOF
	}
	n, err := readPayload(b.source, p, &b.remaining)
	b.err = err
	return n, err
}

type closeBody struct {
	source *bufio.Reader
}

func (b closeBody) Read(p []byte) (int, error) {
	n, err := b.source.Read(p)
	if err != nil && err != io.EOF {
		return n, readFailure("close-delimited body", err)
	}
	return n, err
}

// readPayload consumes at most the bytes remaining in a fixed body or chunk.
func readPayload(r *bufio.Reader, p []byte, remaining *int64) (int, error) {
	if int64(len(p)) > *remaining {
		p = p[:int(*remaining)]
	}
	n, err := r.Read(p)
	*remaining -= int64(n)
	if err != nil && !(err == io.EOF && *remaining == 0) {
		return n, readFailure("body data", err)
	}
	return n, nil
}

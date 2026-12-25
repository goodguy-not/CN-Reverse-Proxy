package httpmsg

import (
	"bufio"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// chunkedBody strips chunk framing as it streams content to the caller.
type chunkedBody struct {
	source    *bufio.Reader
	remaining int64
	needCRLF  bool
	err       error
}

func (b *chunkedBody) Read(p []byte) (int, error) {
	if b.err != nil {
		return 0, b.err
	}
	if len(p) == 0 {
		return 0, nil
	}
	if b.remaining == 0 {
		if err := b.nextChunk(); err != nil {
			b.err = err
			return 0, err
		}
	}

	n, err := readPayload(b.source, p, &b.remaining)
	b.err = err
	return n, err
}

func (b *chunkedBody) nextChunk() error {
	if b.needCRLF {
		var delimiter [2]byte
		if _, err := io.ReadFull(b.source, delimiter[:]); err != nil {
			return readFailure("chunk data delimiter", err)
		}
		if delimiter != [2]byte{'\r', '\n'} {
			return fmt.Errorf("%w: missing CRLF after chunk data", ErrMalformed)
		}
	}

	line, err := readLine(b.source, maxChunkLineBytes, "chunk-size line", ErrMalformed)
	if err == io.EOF {
		return readFailure("chunk-size line", err)
	}
	if err != nil {
		return err
	}
	size, err := chunkSize(line)
	if err != nil {
		return err
	}
	if size == 0 {
		// Read and validate trailers using the same syntax as initial fields.
		// Trailer fields are discarded, so they cannot affect message framing.
		if _, err := readHeaders(b.source, maxTrailerBytes, "trailer section"); err != nil {
			return err
		}
		return io.EOF
	}
	b.remaining = size
	b.needCRLF = true
	return nil
}

func chunkSize(line string) (int64, error) {
	i := 0
	for i < len(line) && isHex(line[i]) {
		i++
	}
	n, err := strconv.ParseUint(line[:i], 16, 63)
	if err != nil || !validChunkExtensions(line[i:]) {
		return 0, fmt.Errorf("%w: invalid chunk size or extension", ErrMalformed)
	}
	return int64(n), nil
}

func validChunkExtensions(s string) bool {
	for s != "" {
		rest, ok := strings.CutPrefix(strings.TrimLeft(s, " \t"), ";")
		if !ok {
			return false
		}
		rest = strings.TrimLeft(rest, " \t")
		end := tokenEnd(rest)
		if end == 0 {
			return false
		}
		s = rest[end:]

		value, hasValue := strings.CutPrefix(strings.TrimLeft(s, " \t"), "=")
		if !hasValue {
			continue
		}
		value = strings.TrimLeft(value, " \t")
		if strings.HasPrefix(value, "\"") {
			s, ok = afterQuotedString(value)
			if !ok {
				return false
			}
		} else {
			end := tokenEnd(value)
			if end == 0 {
				return false
			}
			s = value[end:]
		}
	}
	return true
}

// afterQuotedString returns the unconsumed suffix after a quoted extension.
func afterQuotedString(s string) (string, bool) {
	for i := 1; i < len(s); i++ {
		switch s[i] {
		case '"':
			return s[i+1:], true
		case '\\':
			i++
		}
		if i >= len(s) || !validFieldByte(s[i]) {
			return "", false
		}
	}
	return "", false
}

package httpmsg

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strings"
)

const (
	maxStartLineBytes  = 8 * 1024
	maxHeaderLineBytes = 8 * 1024
	maxHeaderBytes     = 32 * 1024
	maxTrailerBytes    = 8 * 1024
	maxChunkLineBytes  = 4 * 1024
)

var (
	ErrMalformed          = errors.New("malformed HTTP message")
	ErrHeaderTooLarge     = errors.New("HTTP header or trailer limit exceeded")
	ErrStartLineTooLarge  = errors.New("HTTP start line limit exceeded")
	ErrUnsupported        = errors.New("unsupported HTTP feature")
	ErrUnsupportedVersion = errors.New("unsupported HTTP version")
	ErrTimeout            = errors.New("HTTP read timeout")
)

// readLine reads one CRLF-terminated line, with the delimiter counted in limit.
// EOF alone means no bytes were read. EOF after a partial line is an error.
func readLine(r *bufio.Reader, limit int, part string, limitError error) (string, error) {
	var line []byte
	for {
		fragment, err := r.ReadSlice('\n')
		size := len(line) + len(fragment)
		if size > limit || size == limit && err == bufio.ErrBufferFull {
			return "", fmt.Errorf("%w: %s exceeds %d bytes", limitError, part, limit)
		}
		if err == bufio.ErrBufferFull {
			line = append(line, fragment...)
			continue
		}
		if err != nil {
			if err == io.EOF && len(line) == 0 && len(fragment) == 0 {
				return "", io.EOF
			}
			return "", readFailure(part, err)
		}

		if len(line) > 0 {
			fragment = append(line, fragment...)
		}
		if len(fragment) < 2 || fragment[len(fragment)-2] != '\r' {
			return "", fmt.Errorf("%w: %s must end with CRLF", ErrMalformed, part)
		}
		return string(fragment[:len(fragment)-2]), nil
	}
}

func readFailure(part string, err error) error {
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return fmt.Errorf("%w: %s: %w", ErrMalformed, part, io.ErrUnexpectedEOF)
	}
	var timeout interface{ Timeout() bool }
	if errors.As(err, &timeout) && timeout.Timeout() {
		return fmt.Errorf("%w: %s: %w", ErrTimeout, part, err)
	}
	return fmt.Errorf("read %s: %w", part, err)
}

func readHeaders(r *bufio.Reader, limit int, part string) (Headers, error) {
	var fields Headers
	remaining := limit
	for {
		if remaining < 2 {
			return nil, fmt.Errorf("%w: %s exceeds %d bytes", ErrHeaderTooLarge, part, limit)
		}
		line, err := readLine(r, min(remaining, maxHeaderLineBytes), part, ErrHeaderTooLarge)
		if err == io.EOF {
			return nil, readFailure(part, err)
		}
		if err != nil {
			return nil, err
		}
		if line == "" {
			return fields, nil
		}
		remaining -= len(line) + 2

		name, value, ok := strings.Cut(line, ":")
		if !ok || !isToken(name) || !validFieldValue(value) {
			return nil, fmt.Errorf("%w: invalid field in %s", ErrMalformed, part)
		}
		fields = append(fields, HeaderField{Name: name, Value: value})
	}
}

func validateVersion(version string) error {
	if version == "HTTP/1.1" {
		return nil
	}
	if len(version) != 8 || !strings.HasPrefix(version, "HTTP/") ||
		!isDigit(version[5]) || version[6] != '.' || !isDigit(version[7]) {
		return fmt.Errorf("%w: invalid HTTP version", ErrMalformed)
	}
	return ErrUnsupportedVersion
}

func isToken(s string) bool {
	return s != "" && tokenEnd(s) == len(s)
}

func tokenEnd(s string) int {
	i := 0
	for i < len(s) && (isLetterOrDigit(s[i]) || strings.IndexByte("!#$%&'*+-.^`_|~", s[i]) >= 0) {
		i++
	}
	return i
}

func validFieldValue(s string) bool {
	for i := 0; i < len(s); i++ {
		if !validFieldByte(s[i]) {
			return false
		}
	}
	return true
}

func validFieldByte(b byte) bool {
	return b == '\t' || b >= ' ' && b != 0x7f
}

func isLetterOrDigit(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || isDigit(b)
}

func isDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isHex(b byte) bool {
	return isDigit(b) || b >= 'a' && b <= 'f' || b >= 'A' && b <= 'F'
}

func isDecimal(s string) bool {
	for i := 0; i < len(s); i++ {
		if !isDigit(s[i]) {
			return false
		}
	}
	return s != ""
}

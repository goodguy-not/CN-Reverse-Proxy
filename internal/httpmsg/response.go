package httpmsg

import (
	"bufio"
	"fmt"
	"strconv"
	"strings"
)

// ReadResponse parses one response head using the associated request method.
// Informational responses are returned individually. Read Body to EOF before
// parsing another response from r. After a parse or body error, discard r.
func ReadResponse(r *bufio.Reader, requestMethod string) (*Response, error) {
	line, err := readLine(r, maxStartLineBytes, "status line", ErrStartLineTooLarge)
	if err != nil {
		return nil, err
	}

	version, rest, ok := strings.Cut(line, " ")
	code, reason, hasSeparator := strings.Cut(rest, " ")
	status, err := strconv.Atoi(code)
	if !ok || !hasSeparator || len(code) != 3 || err != nil ||
		status < 100 || status > 599 || !validFieldValue(reason) {
		return nil, fmt.Errorf("%w: invalid status line", ErrMalformed)
	}
	if err := validateVersion(version); err != nil {
		return nil, err
	}

	headers, err := readHeaders(r, maxHeaderBytes, "header section")
	if err != nil {
		return nil, err
	}
	if requestMethod == "CONNECT" && status >= 200 && status < 300 {
		return nil, fmt.Errorf("%w: CONNECT tunnel", ErrUnsupported)
	}

	bodyless := responseHasNoBody(requestMethod, status)
	framing, body, err := frameBody(r, headers, BodyCloseDelimited, bodyless)
	if err != nil {
		return nil, err
	}
	return &Response{
		Version:      version,
		StatusCode:   status,
		ReasonPhrase: reason,
		Headers:      headers,
		Framing:      framing,
		Body:         body,
	}, nil
}

func responseHasNoBody(method string, status int) bool {
	return method == "HEAD" || status < 200 || status == 204 || status == 304
}

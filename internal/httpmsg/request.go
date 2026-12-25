package httpmsg

import (
	"bufio"
	"fmt"
	"net/netip"
	"strconv"
	"strings"
)

// ReadRequest parses one request head. Read its Body to EOF before using r
// for another message. After a parse or body error, discard the stream.
func ReadRequest(r *bufio.Reader) (*Request, error) {
	line, err := readLine(r, maxStartLineBytes, "request line", ErrStartLineTooLarge)
	if err != nil {
		return nil, err
	}
	method, rest, ok := strings.Cut(line, " ")
	target, version, hasVersion := strings.Cut(rest, " ")
	if !ok || !hasVersion || !isToken(method) || target == "" {
		return nil, fmt.Errorf("%w: invalid request line", ErrMalformed)
	}
	if err := validateVersion(version); err != nil {
		return nil, err
	}
	if method == "CONNECT" || target == "*" || !strings.HasPrefix(target, "/") && strings.Contains(target, "://") {
		return nil, fmt.Errorf("%w: CONNECT or non-origin request target", ErrUnsupported)
	}

	path, query, valid := splitOriginTarget(target)
	if !valid {
		return nil, fmt.Errorf("%w: invalid origin-form target", ErrMalformed)
	}

	headers, err := readHeaders(r, maxHeaderBytes, "header section")
	if err != nil {
		return nil, err
	}
	hosts := headers.Values("Host")
	if len(hosts) != 1 || !validHost(hosts[0]) {
		return nil, fmt.Errorf("%w: expected exactly one valid Host field", ErrMalformed)
	}
	framing, body, err := frameBody(r, headers, BodyNone, false)
	if err != nil {
		return nil, err
	}
	if requestsUpgrade(headers) {
		return nil, fmt.Errorf("%w: protocol upgrade", ErrUnsupported)
	}

	return &Request{
		Method:  method,
		Target:  target,
		Path:    path,
		Query:   query,
		Version: version,
		Host:    hosts[0],
		Headers: headers,
		Framing: framing,
		Body:    body,
	}, nil
}

func splitOriginTarget(target string) (path, query string, valid bool) {
	path, query, _ = strings.Cut(target, "?")
	return path, query, strings.HasPrefix(path, "/") && validTargetPart(path, false) && validTargetPart(query, true)
}

func validTargetPart(s string, query bool) bool {
	for i := 0; i < len(s); i++ {
		b := s[i]
		switch {
		case b == '%':
			if i+2 >= len(s) || !isHex(s[i+1]) || !isHex(s[i+2]) {
				return false
			}
			i += 2
		case isLetterOrDigit(b), strings.IndexByte("-._~!$&'()*+,;=:@/", b) >= 0, query && b == '?':
		default:
			return false
		}
	}
	return true
}

func validHost(value string) bool {
	if strings.HasPrefix(value, "[") {
		literal, rest, ok := strings.Cut(value[1:], "]")
		ip, err := netip.ParseAddr(literal)
		return ok && err == nil && ip.Is6() && ip.Zone() == "" &&
			(rest == "" || strings.HasPrefix(rest, ":") && validHostPort(rest[1:]))
	}

	host, port, hasPort := strings.Cut(value, ":")
	if hasPort && !validHostPort(port) {
		return false
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		return ip.Is4()
	}
	host = strings.TrimSuffix(host, ".")
	if len(host) == 0 || len(host) > 253 {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) > 1 && isDecimal(labels[len(labels)-1]) {
		return false // A dotted numeric address must pass the IP parser.
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for i := 0; i < len(label); i++ {
			if !isLetterOrDigit(label[i]) && label[i] != '-' {
				return false
			}
		}
	}
	return true
}

func validHostPort(port string) bool {
	number, err := strconv.ParseUint(port, 10, 16)
	return isDecimal(port) && err == nil && number > 0
}

func requestsUpgrade(headers Headers) bool {
	if len(headers.Values("Upgrade")) > 0 {
		return true
	}
	for _, value := range headers.Values("Connection") {
		for _, option := range strings.Split(value, ",") {
			if strings.EqualFold(strings.Trim(option, " \t"), "upgrade") {
				return true
			}
		}
	}
	return false
}

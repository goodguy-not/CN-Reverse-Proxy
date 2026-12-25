package httpmsg

import (
	"fmt"
	"strings"
)

// sanitizeHeaders keeps end-to-end fields in their original order. Framing
// fields are added separately from the parsed body metadata.
func sanitizeHeaders(in Headers, request bool) (Headers, error) {
	nominated := make(map[string]struct{})
	for _, value := range in.Values("Connection") {
		for _, option := range strings.Split(value, ",") {
			option = strings.Trim(option, " \t")
			if option == "" {
				continue
			}
			if !isToken(option) {
				return nil, fmt.Errorf("%w: invalid Connection option", ErrMalformed)
			}
			nominated[strings.ToLower(option)] = struct{}{}
		}
	}

	out := make(Headers, 0, len(in))
	for _, field := range in {
		if !isToken(field.Name) || !validFieldValue(field.Value) {
			return nil, fmt.Errorf("%w: invalid header field for encoding", ErrMalformed)
		}
		name := strings.ToLower(field.Name)
		if _, remove := nominated[name]; remove {
			continue
		}
		switch name {
		case "connection", "proxy-connection", "keep-alive", "te", "trailer",
			"transfer-encoding", "upgrade", "proxy-authorization", "proxy-authenticate", "content-length":
			continue
		}
		if request && replaceRequestHeader(name) {
			continue
		}
		out = append(out, field)
	}
	return out, nil
}

func replaceRequestHeader(name string) bool {
	switch name {
	case "host", "forwarded", "x-real-ip", "x-original-forwarded-for", "client-ip", "true-client-ip", "cf-connecting-ip":
		return true
	default:
		return strings.HasPrefix(name, "x-forwarded-")
	}
}

func (h *Headers) add(name, value string) {
	*h = append(*h, HeaderField{Name: name, Value: " " + value})
}

package httpmsg

import (
	"fmt"
	"io"
	"strconv"
)

func addBodyHeaders(headers *Headers, framing BodyFraming, body io.Reader) error {
	switch framing.Kind {
	case BodyNone:
	case BodyContentLength:
		if framing.ContentLength < 0 || framing.ContentLength > 0 && body == nil {
			return fmt.Errorf("%w: invalid fixed-length body metadata", ErrMalformed)
		}
		headers.add("Content-Length", strconv.FormatInt(framing.ContentLength, 10))
	case BodyChunked, BodyCloseDelimited:
		if body == nil {
			return fmt.Errorf("%w: missing body reader", ErrMalformed)
		}
		if framing.Kind == BodyChunked {
			headers.add("Transfer-Encoding", "chunked")
		}
	default:
		return fmt.Errorf("%w: unknown body framing", ErrMalformed)
	}
	return nil
}

func writeBody(w io.Writer, framing BodyFraming, body io.Reader) error {
	switch framing.Kind {
	case BodyContentLength:
		if framing.ContentLength == 0 {
			return nil
		}
		n, err := io.Copy(w, io.LimitReader(body, framing.ContentLength))
		if err != nil {
			return err
		}
		if n != framing.ContentLength {
			return io.ErrUnexpectedEOF
		}
	case BodyChunked:
		return writeChunks(w, body)
	case BodyCloseDelimited:
		_, err := io.Copy(w, body)
		return err
	}
	return nil
}

func writeChunks(w io.Writer, body io.Reader) error {
	var payload [16 * 1024]byte
	emptyReads := 0
	for {
		n, readErr := body.Read(payload[:])
		if n > 0 {
			emptyReads = 0
			if err := writeString(w, strconv.FormatInt(int64(n), 16)+"\r\n"); err != nil {
				return err
			}
			if written, err := w.Write(payload[:n]); err != nil {
				return err
			} else if written != n {
				return io.ErrShortWrite
			}
			if err := writeString(w, "\r\n"); err != nil {
				return err
			}
		} else if readErr == nil {
			emptyReads++
			if emptyReads == 100 {
				return io.ErrNoProgress
			}
		}

		if readErr == io.EOF {
			return writeString(w, "0\r\n\r\n")
		}
		if readErr != nil {
			return readErr
		}
	}
}

func writeString(w io.Writer, value string) error {
	n, err := io.WriteString(w, value)
	if err == nil && n != len(value) {
		return io.ErrShortWrite
	}
	return err
}

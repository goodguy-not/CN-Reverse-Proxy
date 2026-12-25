package proxy

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io"
	"net"
	"sync"
	"testing"
	"time"

	"cn-reverse-proxy/internal/httpmsg"
)

const routedGET = "GET / HTTP/1.1\r\nHost: alpha.test\r\n\r\n"

func TestForwardGETRewritesBothHeaderSetsAndSelectsFirstDestination(t *testing.T) {
	first := startRawUpstream(t, func(conn net.Conn) error {
		request, err := readUpstreamRequest(conn)
		if err != nil {
			return err
		}
		if request.Method != "GET" || request.Target != "/inspect?x=%2F" || request.Host != conn.LocalAddr().String() {
			return fmt.Errorf("unexpected upstream request: %s %s Host=%q", request.Method, request.Target, request.Host)
		}
		for name, want := range map[string]string{
			"Connection":        "close",
			"X-Forwarded-For":   "127.0.0.1",
			"X-Forwarded-Host":  "ALPHA.TEST:8080",
			"X-Forwarded-Proto": "http",
			"Via":               "1.1 cn-reverse-proxy",
			"X-End-To-End":      "request",
		} {
			values := request.Headers.Values(name)
			if len(values) != 1 || values[0] != want {
				return fmt.Errorf("upstream %s = %q, want %q", name, values, want)
			}
		}
		if len(request.Headers.Values("X-Test")) != 0 || len(request.Headers.Values("Forwarded")) != 0 {
			return errors.New("client hop-by-hop or spoofed forwarding field reached upstream")
		}

		_, err = io.WriteString(conn, "HTTP/1.1 201 Created\r\nConnection: x-test\r\nX-Test: response\r\n"+
			"X-End-To-End: preserved\r\nSet-Cookie: a=1\r\nSet-Cookie: b=2\r\nContent-Length: 2\r\n\r\nok")
		return err
	})
	second := startRawUpstream(t, func(net.Conn) error {
		return errors.New("backup destination was dialed")
	})
	addr, _, _ := startTestReceiver(t, testHTTPHandler(t, first, second).handle, ignoreTestConnection)
	client := sendProxyRequest(t, addr, []byte("GET /inspect?x=%2F HTTP/1.1\r\nHost: ALPHA.TEST:8080\r\n"+
		"Connection: X-Test\r\nX-Test: request\r\nX-End-To-End: request\r\n"+
		"Forwarded: for=192.0.2.1\r\nX-Forwarded-For: 192.0.2.1\r\n"+
		"X-Forwarded-Host: spoof.test\r\nX-Forwarded-Proto: https\r\n\r\n"))

	response := readProxyResponse(t, client, "GET", 201)
	if response.ReasonPhrase != "Created" {
		t.Errorf("reason = %q, want Created", response.ReasonPhrase)
	}
	for name, want := range map[string]string{"Connection": "close", "X-End-To-End": "preserved", "Via": "1.1 cn-reverse-proxy"} {
		if got := response.Headers.Values(name); len(got) != 1 || got[0] != want {
			t.Errorf("downstream %s = %q, want %q", name, got, want)
		}
	}
	if got := response.Headers.Values("X-Test"); len(got) != 0 {
		t.Errorf("response hop-by-hop field was forwarded: %q", got)
	}
	if got := response.Headers.Values("Set-Cookie"); len(got) != 2 || got[0] != "a=1" || got[1] != "b=2" {
		t.Errorf("Set-Cookie = %q, want separate values", got)
	}
	requireProxyBody(t, response.Body, []byte("ok"))
}

func TestForwardBinaryPOST(t *testing.T) {
	for _, tt := range []struct {
		name      string
		framing   httpmsg.BodyKind
		bodyStart string
		bodyEnd   string
	}{
		{name: "fixed length", framing: httpmsg.BodyContentLength, bodyStart: "Content-Length: 6\r\n\r\n"},
		{name: "chunked", framing: httpmsg.BodyChunked, bodyStart: "Transfer-Encoding: chunked\r\n\r\n6\r\n", bodyEnd: "\r\n0\r\n\r\n"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			payload := []byte{0, '\n', '\r', 0x80, 0xff, 'z'}
			upstream := startRawUpstream(t, func(conn net.Conn) error {
				request, err := readUpstreamRequest(conn)
				if err != nil {
					return err
				}
				if request.Method != "POST" || request.Target != "/echo" || request.Framing.Kind != tt.framing {
					return fmt.Errorf("unexpected upstream POST framing: %+v", request.Framing)
				}
				body, err := io.ReadAll(request.Body)
				if err != nil || !bytes.Equal(body, payload) {
					return fmt.Errorf("upstream body = %q, %v; want %q", body, err, payload)
				}
				if _, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\n"+tt.bodyStart); err != nil {
					return err
				}
				if _, err := conn.Write(body); err != nil {
					return err
				}
				if tt.bodyEnd != "" {
					_, err = io.WriteString(conn, tt.bodyEnd)
				}
				return err
			})
			addr, _, _ := startTestReceiver(t, testHTTPHandler(t, upstream).handle, ignoreTestConnection)
			wire := append([]byte("POST /echo HTTP/1.1\r\nHost: alpha.test\r\n"+tt.bodyStart), payload...)
			wire = append(wire, tt.bodyEnd...)
			response := readProxyResponse(t, sendProxyRequest(t, addr, wire), "POST", 200)
			if response.Framing.Kind != tt.framing {
				t.Errorf("response framing = %+v, want %v", response.Framing, tt.framing)
			}
			requireProxyBody(t, response.Body, payload)
		})
	}
}

func TestForwardStreamsRequestBeforeUploadCompletes(t *testing.T) {
	prefixReceived := make(chan struct{})
	upstream := startRawUpstream(t, func(conn net.Conn) error {
		request, err := readUpstreamRequest(conn)
		if err != nil {
			return err
		}
		var prefix [2]byte
		if _, err := io.ReadFull(request.Body, prefix[:]); err != nil {
			return err
		}
		if string(prefix[:]) != "ab" {
			return fmt.Errorf("upstream body prefix = %q, want ab", prefix[:])
		}
		close(prefixReceived)
		remaining, err := io.ReadAll(request.Body)
		if err != nil || string(remaining) != "cde" {
			return fmt.Errorf("upstream remaining body = %q, %v; want cde", remaining, err)
		}
		_, err = io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
		return err
	})

	addr, _, _ := startTestReceiver(t, testHTTPHandler(t, upstream).handle, ignoreTestConnection)
	client := sendProxyRequest(t, addr, []byte("POST /echo HTTP/1.1\r\nHost: alpha.test\r\nContent-Length: 5\r\n\r\nab"))
	select {
	case <-prefixReceived:
	case <-time.After(testTimeout):
		t.Fatal("proxy did not forward the prefix while the upload was still in progress")
	}
	if _, err := io.WriteString(client, "cde"); err != nil {
		t.Fatal(err)
	}
	requireProxyBody(t, readProxyResponse(t, client, "POST", 200).Body, nil)
}

func TestForwardResponseFramingAndInformationalResponses(t *testing.T) {
	for _, tt := range []struct {
		name, method, response string
		status                 int
		kind                   httpmsg.BodyKind
		length                 string
		body                   []byte
	}{
		{
			name: "close-delimited", method: "GET", status: 200, kind: httpmsg.BodyCloseDelimited,
			response: "HTTP/1.1 200 OK\r\n\r\na\x00\xff", body: []byte{'a', 0, 0xff},
		},
		{
			name: "HEAD", method: "HEAD", status: 200, kind: httpmsg.BodyNone, length: "123",
			response: "HTTP/1.1 200 OK\r\nContent-Length: 123\r\n\r\n",
		},
		{
			name: "204", method: "GET", status: 204, kind: httpmsg.BodyNone,
			response: "HTTP/1.1 204 No Content\r\n\r\n",
		},
		{
			name: "304", method: "GET", status: 304, kind: httpmsg.BodyNone, length: "42",
			response: "HTTP/1.1 304 Not Modified\r\nContent-Length: 42\r\n\r\n",
		},
		{
			name: "skip informational", method: "GET", status: 200, kind: httpmsg.BodyContentLength, length: "3",
			response: "HTTP/1.1 100 Continue\r\n\r\nHTTP/1.1 103 Early Hints\r\nLink: </style.css>; rel=preload\r\n\r\n" +
				"HTTP/1.1 200 OK\r\nContent-Length: 3\r\n\r\nend",
			body: []byte("end"),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			upstream := startRawUpstream(t, func(conn net.Conn) error {
				request, err := readUpstreamRequest(conn)
				if err != nil {
					return err
				}
				if request.Method != tt.method {
					return fmt.Errorf("upstream method = %s, want %s", request.Method, tt.method)
				}
				_, err = io.WriteString(conn, tt.response)
				return err
			})
			addr, _, _ := startTestReceiver(t, testHTTPHandler(t, upstream).handle, ignoreTestConnection)
			client := sendProxyRequest(t, addr, []byte(tt.method+" / HTTP/1.1\r\nHost: alpha.test\r\n\r\n"))
			r := bufio.NewReader(client)
			response, err := httpmsg.ReadResponse(r, tt.method)
			if err != nil {
				t.Fatal(err)
			}
			if response.StatusCode != tt.status || response.Framing.Kind != tt.kind {
				t.Errorf("response = %d, %+v; want %d, %v", response.StatusCode, response.Framing, tt.status, tt.kind)
			}
			values := response.Headers.Values("Content-Length")
			if tt.length == "" && len(values) != 0 || tt.length != "" && (len(values) != 1 || values[0] != tt.length) {
				t.Errorf("Content-Length = %q, want %q", values, tt.length)
			}
			requireProxyBody(t, response.Body, tt.body)
			requireProxyBody(t, r, nil)
		})
	}
}

func TestForwardConcurrentClients(t *testing.T) {
	const clients = 3
	arrived := make(chan struct{}, clients)
	release := make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	defer unblock()

	upstream := startRawUpstream(t, func(conn net.Conn) error {
		if _, err := readUpstreamRequest(conn); err != nil {
			return err
		}
		arrived <- struct{}{}
		select {
		case <-release:
			_, err := io.WriteString(conn, "HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
			return err
		case <-time.After(testTimeout):
			return errors.New("concurrent upstream handler was not released")
		}
	})
	addr, _, _ := startTestReceiver(t, testHTTPHandler(t, upstream).handle, ignoreTestConnection)
	connections := make([]net.Conn, 0, clients)
	for range clients {
		connections = append(connections, sendProxyRequest(t, addr, []byte(routedGET)))
	}
	timer := time.NewTimer(testTimeout)
	defer timer.Stop()
	for range clients {
		select {
		case <-arrived:
		case <-timer.C:
			t.Fatal("proxy did not connect all clients concurrently")
		}
	}
	unblock()
	for _, conn := range connections {
		requireProxyBody(t, readProxyResponse(t, conn, "GET", 200).Body, []byte("ok"))
	}
}

func startRawUpstream(t *testing.T, serve func(net.Conn) error) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var handlers sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				if !errors.Is(err, net.ErrClosed) {
					t.Errorf("accept upstream: %v", err)
				}
				return
			}
			handlers.Add(1)
			go func(conn net.Conn) {
				defer handlers.Done()
				defer conn.Close()
				if err := conn.SetDeadline(time.Now().Add(testTimeout)); err != nil {
					t.Errorf("set upstream fixture deadline: %v", err)
					return
				}
				if err := serve(conn); err != nil {
					t.Errorf("upstream fixture: %v", err)
				}
			}(conn)
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		handlers.Wait()
	})
	return listener.Addr().String()
}

func readUpstreamRequest(conn net.Conn) (*httpmsg.Request, error) {
	return httpmsg.ReadRequest(bufio.NewReader(conn))
}

func sendProxyRequest(t *testing.T, addr string, wire []byte) net.Conn {
	t.Helper()
	client := dialTestReceiver(t, addr)
	if _, err := client.Write(wire); err != nil {
		t.Fatal(err)
	}
	return client
}

func requireProxyBody(t *testing.T, body io.Reader, want []byte) {
	t.Helper()
	got, err := io.ReadAll(body)
	if err != nil || !bytes.Equal(got, want) {
		t.Errorf("body = %q, %v; want %q", got, err, want)
	}
}

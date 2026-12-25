package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestInspectResponseNominatesTestHeaderOnClose(t *testing.T) {
	mux := http.NewServeMux()
	registerFrontend(mux, "Frontend 1", "http://backend:3000/health")
	server := httptest.NewServer(mux)
	defer server.Close()

	client, err := net.DialTimeout("tcp", server.Listener.Addr().String(), 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	if err := client.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}

	_, err = io.WriteString(client, "GET /inspect HTTP/1.1\r\nHost: frontend1:3000\r\nConnection: close\r\n"+
		"X-Forwarded-For: 192.0.2.42\r\nX-Forwarded-Host: alpha.test\r\nX-Forwarded-Proto: http\r\n"+
		"Via: 1.1 cn-reverse-proxy\r\nCookie: demo=local\r\nAuthorization: Basic demo\r\n\r\n")
	if err != nil {
		t.Fatal(err)
	}

	var raw bytes.Buffer
	response, err := http.ReadResponse(bufio.NewReader(io.TeeReader(client, &raw)), &http.Request{Method: "GET"})
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	head, _, _ := strings.Cut(raw.String(), "\r\n\r\n")
	if !slices.Contains(strings.Split(head, "\r\n"), "Connection: X-Test, close") {
		t.Errorf("wire response omitted the connection nomination: %q", head)
	}
	if response.StatusCode != 200 || response.Header.Get("X-Test") != "response" ||
		response.Header.Get("X-End-To-End") != "preserved" {
		t.Errorf("unexpected inspect response: %s, %+v", response.Status, response.Header)
	}

	var fields map[string]string
	if err := json.NewDecoder(response.Body).Decode(&fields); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"host":              "frontend1:3000",
		"connection":        "close",
		"x_test":            "",
		"x_forwarded_for":   "192.0.2.42",
		"x_forwarded_host":  "alpha.test",
		"x_forwarded_proto": "http",
		"via":               "1.1 cn-reverse-proxy",
	}
	if !reflect.DeepEqual(fields, want) {
		t.Errorf("inspection body = %+v, want %+v", fields, want)
	}
}

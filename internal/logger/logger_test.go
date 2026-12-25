package logger

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLogWritesStructuredUTCRecord(t *testing.T) {
	var output bytes.Buffer
	sink := New(&output)
	input := Record{
		Level: Info, Event: "http_request_received", RequestID: NewID(),
		Protocol: "http", Path: "/one\ntwo",
	}
	if err := sink.Log(input); err != nil {
		t.Fatal(err)
	}
	if strings.Count(output.String(), "\n") != 1 || !strings.HasSuffix(output.String(), "\n") {
		t.Fatalf("record is not exactly one line: %q", output.String())
	}
	var record Record
	if err := json.Unmarshal(output.Bytes(), &record); err != nil {
		t.Fatal(err)
	}
	if record.Level != input.Level || record.Event != input.Event || record.RequestID != input.RequestID ||
		record.Protocol != input.Protocol || record.Path != input.Path {
		t.Errorf("unexpected record: %+v", record)
	}
	if record.Timestamp.IsZero() || record.Timestamp.Location() != time.UTC {
		t.Errorf("timestamp = %v, want a UTC timestamp", record.Timestamp)
	}
}

func TestConcurrentLoggingAndIdentifierGeneration(t *testing.T) {
	var output bytes.Buffer
	sink := New(&output)
	const count = 200

	var workers sync.WaitGroup
	workers.Add(count)
	for range count {
		go func() {
			defer workers.Done()
			id := NewID()
			if err := sink.Log(Record{Level: Info, Event: "http_request_received", RequestID: id}); err != nil {
				t.Error(err)
			}
		}()
	}
	workers.Wait()

	lines := strings.Split(strings.TrimSuffix(output.String(), "\n"), "\n")
	if len(lines) != count {
		t.Fatalf("line count = %d, want %d", len(lines), count)
	}
	seen := make(map[string]bool)
	for _, line := range lines {
		var record Record
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("invalid record %q: %v", line, err)
		}
		if record.RequestID == "" || seen[record.RequestID] {
			t.Errorf("invalid or duplicate request ID %q", record.RequestID)
		}
		seen[record.RequestID] = true
	}
}

func TestOpenAppendsAcrossReinitialization(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "proxy.log")
	for _, event := range []string{"proxy_started", "proxy_restarted"} {
		sink, err := Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := sink.Log(Record{Level: Info, Event: event}); err != nil {
			sink.Close()
			t.Fatal(err)
		}
		if err := sink.Close(); err != nil {
			t.Fatal(err)
		}
		if err := sink.Close(); err != nil {
			t.Fatalf("second close: %v", err)
		}
		if err := sink.Log(Record{Level: Info, Event: "after_close"}); !errors.Is(err, ErrClosed) {
			t.Errorf("write after close = %v, want ErrClosed", err)
		}
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("appended %d lines, want 2", len(lines))
	}
	for i, want := range []string{"proxy_started", "proxy_restarted"} {
		var record Record
		if err := json.Unmarshal([]byte(lines[i]), &record); err != nil {
			t.Fatal(err)
		}
		if record.Event != want {
			t.Errorf("event %d = %q, want %q", i, record.Event, want)
		}
	}
}

func TestLoggerSurfacesOpenAndWriteErrors(t *testing.T) {
	tmp := t.TempDir()
	blocker := filepath.Join(tmp, "file")
	if err := os.WriteFile(blocker, []byte("block"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{"", tmp, filepath.Join(blocker, "proxy.log")} {
		if sink, err := Open(path); err == nil {
			sink.Close()
			t.Errorf("Open(%q) unexpectedly succeeded", path)
		}
	}

	failed := errors.New("injected write failure")
	for _, want := range []error{failed, io.ErrShortWrite} {
		writerErr := want
		if want == io.ErrShortWrite {
			writerErr = nil // A short write without an error must still fail.
		}
		sink := New(shortWriter{err: writerErr})
		if err := sink.Log(Record{Level: Info, Event: "test"}); !errors.Is(err, want) {
			t.Errorf("Log error = %v, want %v", err, want)
		}
	}
}

type shortWriter struct {
	err error
}

func (w shortWriter) Write([]byte) (int, error) {
	return 0, w.err
}

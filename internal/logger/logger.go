// Package logger writes correlated proxy events as JSON Lines.
package logger

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Level string

const (
	Info  Level = "INFO"
	Warn  Level = "WARN"
	Error Level = "ERROR"
)

// Record contains only the structured metadata emitted by the proxy.
type Record struct {
	Timestamp             time.Time `json:"timestamp"`
	Level                 Level     `json:"level"`
	Event                 string    `json:"event"`
	RequestID             string    `json:"request_id,omitempty"`
	ConnectionID          string    `json:"connection_id,omitempty"`
	Protocol              string    `json:"protocol,omitempty"`
	ClientIP              string    `json:"client_ip,omitempty"`
	Method                string    `json:"method,omitempty"`
	Host                  string    `json:"host,omitempty"`
	Path                  string    `json:"path,omitempty"`
	RouteHost             string    `json:"route_host,omitempty"`
	PathPrefix            string    `json:"path_prefix,omitempty"`
	UpstreamGroup         string    `json:"upstream_group,omitempty"`
	BalancingPolicy       string    `json:"balancing_policy,omitempty"`
	Upstream              string    `json:"upstream,omitempty"`
	Status                int       `json:"status,omitempty"`
	RetryAfterSeconds     int64     `json:"retry_after_seconds,omitempty"`
	Outcome               string    `json:"outcome,omitempty"`
	Category              string    `json:"category,omitempty"`
	Message               string    `json:"message,omitempty"`
	DurationMS            *int64    `json:"duration_ms,omitempty"`
	BytesClientToUpstream *int64    `json:"bytes_client_to_upstream,omitempty"`
	BytesUpstreamToClient *int64    `json:"bytes_upstream_to_client,omitempty"`
}

type Logger struct {
	mu     sync.Mutex
	writer io.Writer
	file   *os.File
	closed bool
}

var ErrClosed = errors.New("proxy logger is closed")

// New uses a caller-owned writer and is useful for in-memory logging.
func New(writer io.Writer) *Logger {
	return &Logger{writer: writer}
}

// Open creates missing parent directories and appends to the named file.
func Open(path string) (*Logger, error) {
	if strings.TrimSpace(path) == "" {
		return nil, errors.New("proxy log file path is empty")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0750); err != nil {
		return nil, fmt.Errorf("create proxy log directory: %w", err)
	}
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		return nil, fmt.Errorf("open proxy log file: %w", err)
	}
	return &Logger{writer: file, file: file}, nil
}

// NewID creates an internal identifier independent of client headers.
func NewID() string {
	return rand.Text()
}

// Log synchronously writes one complete JSON record under the write lock.
func (l *Logger) Log(record Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return ErrClosed
	}
	record.Timestamp = time.Now().UTC()
	line, err := json.Marshal(record)
	if err != nil {
		return fmt.Errorf("encode proxy log record: %w", err)
	}
	line = append(line, '\n')
	n, err := l.writer.Write(line)
	if err != nil {
		return fmt.Errorf("write proxy log record: %w", err)
	}
	if n != len(line) {
		return fmt.Errorf("write proxy log record: %w", io.ErrShortWrite)
	}
	return nil
}

// Close releases a file owned by Open. An injected writer remains caller-owned.
func (l *Logger) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil
	}
	l.closed = true
	if l.file != nil {
		if err := l.file.Close(); err != nil {
			return fmt.Errorf("close proxy log file: %w", err)
		}
	}
	return nil
}

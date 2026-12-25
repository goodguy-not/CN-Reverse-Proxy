package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
)

type Config struct {
	HTTPListenAddr      string              `json:"http_listen_addr"`
	TCPListenAddr       string              `json:"tcp_listen_addr"`
	UpstreamGroups      map[string][]string `json:"upstream_groups"`
	Routes              []Route             `json:"routes"`
	LoadBalancingPolicy string              `json:"load_balancing_policy"`
	RateLimit           RateLimit           `json:"rate_limit"`
	SSHUpstream         string              `json:"ssh_upstream"`
	Timeouts            Timeouts            `json:"timeouts"`
	Logging             Logging             `json:"logging"`
}

type Route struct {
	Host       string   `json:"host"`
	PathPrefix string   `json:"path_prefix"`
	Methods    []string `json:"methods"`
	Upstream   string   `json:"upstream"`
}

type RateLimit struct {
	MaxRequests   int   `json:"max_requests"`
	WindowSeconds int64 `json:"window_seconds"`
}

type Logging struct {
	FilePath string `json:"file_path"`
}

type Timeouts struct {
	HeaderReadSeconds      int64 `json:"header_read_seconds"`
	BodyReadSeconds        int64 `json:"body_read_seconds"`
	UpstreamConnectSeconds int64 `json:"upstream_connect_seconds"`
	UpstreamIOSeconds      int64 `json:"upstream_io_seconds"`
	DownstreamWriteSeconds int64 `json:"downstream_write_seconds"`
}

func Load(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, fmt.Errorf("open proxy config: %w", err)
	}
	defer file.Close()

	cfg := &Config{
		HTTPListenAddr:      ":8080",
		TCPListenAddr:       ":2222",
		LoadBalancingPolicy: "round_robin",
		RateLimit:           RateLimit{MaxRequests: 100, WindowSeconds: 60},
		Logging:             Logging{FilePath: "logs/proxy.log"},
		Timeouts: Timeouts{
			HeaderReadSeconds:      5,
			BodyReadSeconds:        30,
			UpstreamConnectSeconds: 3,
			UpstreamIOSeconds:      30,
			DownstreamWriteSeconds: 30,
		},
	}
	decoder := json.NewDecoder(file)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return Config{}, fmt.Errorf("decode proxy config %q: %w", path, err)
	}
	if cfg == nil {
		return Config{}, fmt.Errorf("proxy config %q must be a JSON object", path)
	}
	var extra json.RawMessage
	if err := decoder.Decode(&extra); err != io.EOF {
		return Config{}, fmt.Errorf("proxy config %q contains trailing data after the JSON object", path)
	}

	if err := cfg.validate(); err != nil {
		return Config{}, fmt.Errorf("validate proxy config %q: %w", path, err)
	}
	return *cfg, nil
}

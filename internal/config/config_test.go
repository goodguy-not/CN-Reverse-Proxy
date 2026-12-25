package config

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const validConfig = `{
  "upstream_groups": {
    "frontend": ["frontend1:3000", "frontend2:3000"],
    "backend": ["backend:3000"]
  },
  "routes": [
    {"host": "alpha.test", "path_prefix": "/", "upstream": "frontend"},
    {"host": "alpha.test", "path_prefix": "/echo", "methods": ["POST"], "upstream": "backend"}
  ],
  "ssh_upstream": "ssh-server:22"
}`

func loadText(t *testing.T, data string) (Config, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "proxy.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return Load(path)
}

func withSettings(settings string) string {
	return strings.TrimSuffix(validConfig, "}") + ",\n" + settings + "\n}"
}

func TestLoadValidConfig(t *testing.T) {
	cfg, err := loadText(t, validConfig+"\n")
	if err != nil {
		t.Fatal(err)
	}
	want := Config{
		HTTPListenAddr: ":8080",
		TCPListenAddr:  ":2222",
		UpstreamGroups: map[string][]string{
			"frontend": {"frontend1:3000", "frontend2:3000"},
			"backend":  {"backend:3000"},
		},
		Routes: []Route{
			{Host: "alpha.test", PathPrefix: "/", Upstream: "frontend"},
			{Host: "alpha.test", PathPrefix: "/echo", Methods: []string{"POST"}, Upstream: "backend"},
		},
		LoadBalancingPolicy: "round_robin",
		RateLimit:           RateLimit{MaxRequests: 100, WindowSeconds: 60},
		SSHUpstream:         "ssh-server:22",
		Logging:             Logging{FilePath: "logs/proxy.log"},
		Timeouts: Timeouts{
			HeaderReadSeconds:      5,
			BodyReadSeconds:        30,
			UpstreamConnectSeconds: 3,
			UpstreamIOSeconds:      30,
			DownstreamWriteSeconds: 30,
		},
	}
	if !reflect.DeepEqual(cfg, want) {
		t.Errorf("Load() = %#v, want %#v", cfg, want)
	}
}

func TestLoadConfigOverrides(t *testing.T) {
	cfg, err := loadText(t, withSettings(`
  "http_listen_addr": "127.0.0.1:8081",
  "tcp_listen_addr": "[::1]:2223",
  "rate_limit": {"max_requests": 3},
  "logging": {"file_path": "runtime/override.log"},
  "timeouts": {"header_read_seconds": 2, "upstream_connect_seconds": 1, "upstream_io_seconds": 7}
`))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.HTTPListenAddr != "127.0.0.1:8081" || cfg.TCPListenAddr != "[::1]:2223" {
		t.Errorf("unexpected listener overrides: %q, %q", cfg.HTTPListenAddr, cfg.TCPListenAddr)
	}
	if want := (RateLimit{MaxRequests: 3, WindowSeconds: 60}); cfg.RateLimit != want {
		t.Errorf("rate_limit = %+v, want %+v", cfg.RateLimit, want)
	}
	if cfg.Logging.FilePath != "runtime/override.log" {
		t.Errorf("logging.file_path = %q, want runtime/override.log", cfg.Logging.FilePath)
	}
	wantTimeouts := Timeouts{
		HeaderReadSeconds:      2,
		BodyReadSeconds:        30,
		UpstreamConnectSeconds: 1,
		UpstreamIOSeconds:      7,
		DownstreamWriteSeconds: 30,
	}
	if cfg.Timeouts != wantTimeouts {
		t.Errorf("timeouts = %+v, want %+v", cfg.Timeouts, wantTimeouts)
	}
}

func TestLoadLoggingFilePath(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{"omitted logging", validConfig, "logs/proxy.log"},
		{"omitted file path", withSettings(`"logging": {}`), "logs/proxy.log"},
		{"explicit override", withSettings(`"logging": {"file_path": "/logs/custom.log"}`), "/logs/custom.log"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			cfg, err := loadText(t, tt.data)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.Logging.FilePath; got != tt.want {
				t.Errorf("logging.file_path = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLoadRejectsInvalidConfig(t *testing.T) {
	tests := []struct {
		name string
		data string
		want string
	}{
		{
			name: "malformed JSON",
			data: `{"routes": [}`,
			want: "decode proxy config",
		},
		{
			name: "trailing JSON",
			data: validConfig + " {}",
			want: "trailing data",
		},
		{
			name: "invalid listener",
			data: withSettings(`"http_listen_addr": "no port"`),
			want: "http_listen_addr: invalid address",
		},
		{
			name: "invalid listener port",
			data: withSettings(`"tcp_listen_addr": ":0"`),
			want: "tcp_listen_addr: invalid port",
		},
		{
			name: "duplicate listener",
			data: withSettings(`"tcp_listen_addr": "0.0.0.0:08080"`),
			want: "duplicate",
		},
		{
			name: "invalid destination hostname",
			data: strings.Replace(validConfig, "frontend1:3000", "-frontend1:3000", 1),
			want: "invalid host",
		},
		{
			name: "invalid destination port",
			data: strings.Replace(validConfig, "frontend1:3000", "frontend1:65536", 1),
			want: "invalid port",
		},
		{
			name: "SSH destination needs a host",
			data: strings.Replace(validConfig, "ssh-server:22", ":22", 1),
			want: "ssh_upstream: invalid host",
		},
		{
			name: "unknown upstream",
			data: strings.Replace(validConfig, `"upstream": "frontend"`, `"upstream": "unknown"`, 1),
			want: "unknown upstream group",
		},
		{
			name: "empty upstream group",
			data: strings.Replace(validConfig, `["backend:3000"]`, "[]", 1),
			want: "must contain at least one destination",
		},
		{
			name: "unsupported policy",
			data: withSettings(`"load_balancing_policy": "random"`),
			want: "load_balancing_policy",
		},
		{
			name: "invalid max requests",
			data: withSettings(`"rate_limit": {"max_requests": 0}`),
			want: "rate_limit.max_requests",
		},
		{
			name: "invalid rate window",
			data: withSettings(`"rate_limit": {"window_seconds": -1}`),
			want: "rate_limit.window_seconds",
		},
		{
			name: "invalid header timeout",
			data: withSettings(`"timeouts": {"header_read_seconds": 0}`),
			want: "timeouts.header_read_seconds",
		},
		{
			name: "overflowing upstream timeout",
			data: withSettings(`"timeouts": {"upstream_connect_seconds": 9223372037}`),
			want: "timeouts.upstream_connect_seconds",
		},
		{
			name: "invalid body-read timeout",
			data: withSettings(`"timeouts": {"body_read_seconds": 0}`),
			want: "timeouts.body_read_seconds",
		},
		{
			name: "invalid upstream I/O timeout",
			data: withSettings(`"timeouts": {"upstream_io_seconds": -1}`),
			want: "timeouts.upstream_io_seconds",
		},
		{
			name: "overflowing downstream write timeout",
			data: withSettings(`"timeouts": {"downstream_write_seconds": 9223372037}`),
			want: "timeouts.downstream_write_seconds",
		},
		{
			name: "empty log file path",
			data: withSettings(`"logging": {"file_path": " "}`),
			want: "logging.file_path",
		},
		{
			name: "empty string log file path",
			data: withSettings(`"logging": {"file_path": ""}`),
			want: "logging.file_path must not be empty",
		},
		{
			name: "empty route host",
			data: strings.Replace(validConfig, `"alpha.test"`, `""`, 1),
			want: "routes[0].host",
		},
		{
			name: "query in prefix",
			data: strings.Replace(validConfig, "/echo", "/echo?foo=bar", 1),
			want: "path_prefix",
		},
		{
			name: "invalid HTTP method",
			data: strings.Replace(validConfig, "POST", "PO ST", 1),
			want: "invalid HTTP method",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := loadText(t, tt.data)
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Load() error = %v, want error containing %q", err, tt.want)
			}
		})
	}
}

func TestLoadRouteAmbiguity(t *testing.T) {
	const rule = `{"host": "alpha.test", "path_prefix": "/echo", "methods": ["POST"], "upstream": "backend"}`
	tests := []struct {
		name          string
		methods       string
		wantAmbiguous bool
	}{
		{name: "overlapping methods", methods: `["GET", "POST"]`, wantAmbiguous: true},
		{name: "all methods overlap", methods: `[]`, wantAmbiguous: true},
		{name: "disjoint methods", methods: `["GET"]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			added := `{"host": "ALPHA.TEST", "path_prefix": "/echo", "methods": ` + tt.methods + `, "upstream": "frontend"}`
			_, err := loadText(t, strings.Replace(validConfig, rule, rule+",\n    "+added, 1))
			if tt.wantAmbiguous {
				if err == nil || !strings.Contains(err.Error(), "ambiguous") {
					t.Errorf("Load() error = %v, want ambiguous route error", err)
				}
			} else if err != nil {
				t.Errorf("Load() rejected disjoint methods: %v", err)
			}
		})
	}
}

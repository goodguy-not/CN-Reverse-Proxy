package config

import (
	"encoding/json"
	"fmt"
	"os"
)

type Config struct {
	HTTPListenAddr string `json:"http_listen_addr"`
	TCPListenAddr  string `json:"tcp_listen_addr"`
}

func Load(path string) (Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("read proxy config: %w", err)
	}

	var cfg Config
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, fmt.Errorf("decode proxy config %q: %w", path, err)
	}
	if cfg.HTTPListenAddr == "" || cfg.TCPListenAddr == "" {
		return Config{}, fmt.Errorf("proxy config %q requires http_listen_addr and tcp_listen_addr", path)
	}

	return cfg, nil
}

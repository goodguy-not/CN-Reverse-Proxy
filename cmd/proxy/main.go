package main

import (
	"flag"
	"log"

	"cn-reverse-proxy/internal/config"
	"cn-reverse-proxy/internal/proxy"
)

func main() {
	configPath := flag.String("config", "config/proxy.json", "path to the proxy JSON configuration")
	flag.Parse()

	cfg, err := config.Load(*configPath)
	if err != nil {
		log.Fatal(err)
	}

	if err := proxy.Run(cfg.HTTPListenAddr, cfg.TCPListenAddr); err != nil {
		log.Fatal(err)
	}
}

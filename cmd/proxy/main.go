package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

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

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	if err := proxy.Run(ctx, cfg); err != nil {
		log.Fatal(err)
	}
}

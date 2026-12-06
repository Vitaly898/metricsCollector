package main

import (
	"context"
	"crypto/rsa"
	"flag"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

func main() {
	cfg, err := parseConfig(os.Args[1:])
	if err == flag.ErrHelp {
		return
	}
	if err != nil {
		log.Fatalf("Failed to parse agent configuration: %v", err)
	}
	var publicKey *rsa.PublicKey
	if cfg.cryptoKey != "" {
		publicKey, err = cryptoutil.LoadPublicKey(cfg.cryptoKey)
		if err != nil {
			log.Fatalf("Failed to load public key: %v", err)
		}
	}
	collector := agent.NewCollector()
	sender := agent.NewSender("http://"+cfg.addr, cfg.key, publicKey)
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()

	a := agent.NewAgent(collector, sender, cfg.pollInterval, cfg.reportInterval, cfg.rateLimit)
	if err := a.Run(ctx); err != nil {
		log.Fatalf("Failed to finish sending metrics: %v", err)
	}
}

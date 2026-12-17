package main

import (
	"context"
	"crypto/rsa"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"syscall"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

func run(args []string) error {
	cfg, err := parseConfig(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse agent configuration: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()
	return runAgent(ctx, cfg)
}

func runAgent(ctx context.Context, cfg agentConfig) (err error) {
	var sender agent.BatchSender
	if cfg.grpcAddr != "" {
		grpcSender, createErr := agent.NewGRPCSender(cfg.grpcAddr)
		if createErr != nil {
			return createErr
		}
		defer func() {
			if closeErr := grpcSender.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close gRPC client: %w", closeErr))
			}
		}()
		sender = grpcSender
	} else {
		var publicKey *rsa.PublicKey
		if cfg.cryptoKey != "" {
			publicKey, err = cryptoutil.LoadPublicKey(cfg.cryptoKey)
			if err != nil {
				return fmt.Errorf("load public key: %w", err)
			}
		}
		sender = agent.NewSender("http://"+cfg.addr, cfg.key, publicKey)
	}
	collector := agent.NewCollector()
	a := agent.NewAgent(collector, sender, cfg.pollInterval, cfg.reportInterval, cfg.rateLimit)
	return a.Run(ctx)
}

package main

import (
	"flag"
	"os"
	"strconv"
)

type agentConfig struct {
	addr           string
	reportInterval int
	pollInterval   int
	key            string
	rateLimit      int
	cryptoKey      string
}

func parseConfig(args []string) (agentConfig, error) {
	var cfg agentConfig
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.StringVar(&cfg.addr, "a", "localhost:8080", "server address")
	fs.IntVar(&cfg.reportInterval, "r", 10, "metrics sending interval in seconds")
	fs.IntVar(&cfg.pollInterval, "p", 2, "metrics polling interval in seconds")
	fs.StringVar(&cfg.key, "k", "", "key for hash")
	fs.IntVar(&cfg.rateLimit, "l", 1, "max concurrent outgoing requests (worker pool size)")
	fs.StringVar(&cfg.cryptoKey, "crypto-key", "", "path to RSA public key PEM file")
	if err := fs.Parse(args); err != nil {
		return cfg, err
	}
	if envAddr, ok := os.LookupEnv("ADDRESS"); ok {
		cfg.addr = envAddr
	}
	if envReportInterval, ok := os.LookupEnv("REPORT_INTERVAL"); ok {
		if v, err := strconv.Atoi(envReportInterval); err == nil {
			cfg.reportInterval = v
		}
	}
	if envPollInterval, ok := os.LookupEnv("POLL_INTERVAL"); ok {
		if v, err := strconv.Atoi(envPollInterval); err == nil {
			cfg.pollInterval = v
		}
	}
	if envKey, ok := os.LookupEnv("KEY"); ok {
		cfg.key = envKey
	}
	if envRateLimit, ok := os.LookupEnv("RATE_LIMIT"); ok {
		if v, err := strconv.Atoi(envRateLimit); err == nil {
			cfg.rateLimit = v
		}
	}
	if envKey, ok := os.LookupEnv("CRYPTO_KEY"); ok {
		cfg.cryptoKey = envKey
	}
	return cfg, nil
}

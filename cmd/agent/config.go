package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/Vitaly898/metricsCollector/internal/config"
)

type agentConfig struct {
	addr           string
	grpcAddr       string
	reportInterval time.Duration
	pollInterval   time.Duration
	key            string
	rateLimit      int
	cryptoKey      string
}

func parseConfig(args []string) (agentConfig, error) {
	cfg := defaultAgentConfig()
	flags := defaultAgentConfig()
	var configPath string
	fs := flag.NewFlagSet("agent", flag.ContinueOnError)
	fs.StringVar(&flags.addr, "a", cfg.addr, "server address")
	fs.StringVar(&flags.grpcAddr, "grpc-address", "", "gRPC server address (empty selects HTTP)")
	fs.Func("r", "metrics sending interval in seconds (default 10)", func(value string) error {
		interval, err := config.ParseSeconds(value)
		if err != nil {
			return err
		}
		flags.reportInterval = interval
		return nil
	})
	fs.Func("p", "metrics polling interval in seconds (default 2)", func(value string) error {
		interval, err := config.ParseSeconds(value)
		if err != nil {
			return err
		}
		flags.pollInterval = interval
		return nil
	})
	fs.StringVar(&flags.key, "k", "", "key for hash")
	fs.IntVar(&flags.rateLimit, "l", cfg.rateLimit, "max concurrent outgoing requests (worker pool size)")
	fs.StringVar(&flags.cryptoKey, "crypto-key", "", "path to RSA public key PEM file")
	fs.StringVar(&configPath, "c", "", "path to JSON configuration file")
	fs.StringVar(&configPath, "config", "", "path to JSON configuration file (alias for -c)")
	if err := fs.Parse(args); err != nil {
		return agentConfig{}, err
	}
	if fs.NArg() != 0 {
		return agentConfig{}, fmt.Errorf("unexpected positional arguments: %q", fs.Args())
	}
	if path, ok := os.LookupEnv("CONFIG"); ok {
		configPath = path
	}
	if configPath != "" {
		if err := loadAgentJSON(configPath, &cfg); err != nil {
			return agentConfig{}, err
		}
	}
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "a":
			cfg.addr = flags.addr
		case "grpc-address":
			cfg.grpcAddr = flags.grpcAddr
		case "r":
			cfg.reportInterval = flags.reportInterval
		case "p":
			cfg.pollInterval = flags.pollInterval
		case "k":
			cfg.key = flags.key
		case "l":
			cfg.rateLimit = flags.rateLimit
		case "crypto-key":
			cfg.cryptoKey = flags.cryptoKey
		}
	})
	applyAgentEnv(&cfg)
	if cfg.reportInterval <= 0 {
		return agentConfig{}, errors.New("report_interval must be positive")
	}
	if cfg.pollInterval <= 0 {
		return agentConfig{}, errors.New("poll_interval must be positive")
	}
	return cfg, nil
}

func defaultAgentConfig() agentConfig {
	return agentConfig{addr: "localhost:8080", reportInterval: 10 * time.Second, pollInterval: 2 * time.Second, rateLimit: 1}
}

type agentJSON struct {
	Addr           *string `json:"address"`
	GRPCAddr       *string `json:"grpc_address"`
	ReportInterval *string `json:"report_interval"`
	PollInterval   *string `json:"poll_interval"`
	Key            *string `json:"key"`
	RateLimit      *int    `json:"rate_limit"`
	CryptoKey      *string `json:"crypto_key"`
}

func loadAgentJSON(path string, cfg *agentConfig) error {
	var file agentJSON
	if err := config.ReadJSON(path, &file); err != nil {
		return err
	}
	if file.Addr != nil {
		cfg.addr = *file.Addr
	}
	if file.GRPCAddr != nil {
		cfg.grpcAddr = *file.GRPCAddr
	}
	if file.ReportInterval != nil {
		interval, err := time.ParseDuration(*file.ReportInterval)
		if err != nil {
			return fmt.Errorf("parse report_interval in config file %q: %w", path, err)
		}
		cfg.reportInterval = interval
	}
	if file.PollInterval != nil {
		interval, err := time.ParseDuration(*file.PollInterval)
		if err != nil {
			return fmt.Errorf("parse poll_interval in config file %q: %w", path, err)
		}
		cfg.pollInterval = interval
	}
	if file.Key != nil {
		cfg.key = *file.Key
	}
	if file.RateLimit != nil {
		cfg.rateLimit = *file.RateLimit
	}
	if file.CryptoKey != nil {
		cfg.cryptoKey = *file.CryptoKey
	}
	return nil
}

func applyAgentEnv(cfg *agentConfig) {
	if envAddr, ok := os.LookupEnv("ADDRESS"); ok {
		cfg.addr = envAddr
	}
	if envAddr, ok := os.LookupEnv("GRPC_ADDRESS"); ok {
		cfg.grpcAddr = envAddr
	}
	if envReportInterval, ok := os.LookupEnv("REPORT_INTERVAL"); ok {
		if v, err := config.ParseSeconds(envReportInterval); err == nil {
			cfg.reportInterval = v
		}
	}
	if envPollInterval, ok := os.LookupEnv("POLL_INTERVAL"); ok {
		if v, err := config.ParseSeconds(envPollInterval); err == nil {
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
}

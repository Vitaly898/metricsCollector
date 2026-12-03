package main

import (
	"errors"
	"flag"
	"os"
	"testing"
)

func TestParseConfig(t *testing.T) {
	flagArgs := []string{"-a", "127.0.0.1:9090", "-r", "5", "-crypto-key", "public.pem", "-p", "1", "-k", "flag-secret", "-l", "3"}
	defaults := agentConfig{addr: "localhost:8080", reportInterval: 10, pollInterval: 2, rateLimit: 1}
	fromFlags := agentConfig{addr: "127.0.0.1:9090", reportInterval: 5, pollInterval: 1, key: "flag-secret", rateLimit: 3, cryptoKey: "public.pem"}
	fromEnv := agentConfig{addr: "env:8081", reportInterval: 7, pollInterval: 4, key: "env-secret", rateLimit: 2, cryptoKey: "env.pem"}
	allEnv := map[string]string{
		"ADDRESS": "env:8081", "REPORT_INTERVAL": "7", "POLL_INTERVAL": "4",
		"KEY": "env-secret", "RATE_LIMIT": "2", "CRYPTO_KEY": "env.pem",
	}
	tests := []struct {
		name string
		args []string
		env  map[string]string
		want agentConfig
	}{
		{name: "defaults", want: defaults},
		{name: "flags", args: flagArgs, want: fromFlags},
		{name: "environment", env: allEnv, want: fromEnv},
		{name: "environment overrides flags", args: flagArgs, env: allEnv, want: fromEnv},
		{name: "empty environment disables encryption", args: []string{"-crypto-key=public.pem"}, env: map[string]string{"CRYPTO_KEY": ""}, want: defaults},
		{
			name: "invalid numeric environment keeps flags", args: flagArgs,
			env:  map[string]string{"REPORT_INTERVAL": "bad", "POLL_INTERVAL": "bad", "RATE_LIMIT": "bad"},
			want: fromFlags,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for _, key := range []string{"ADDRESS", "REPORT_INTERVAL", "POLL_INTERVAL", "KEY", "RATE_LIMIT", "CRYPTO_KEY"} {
				t.Setenv(key, "")
				if err := os.Unsetenv(key); err != nil {
					t.Fatal(err)
				}
			}
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			got, err := parseConfig(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestParseConfigErrors(t *testing.T) {
	if _, err := parseConfig([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("help error = %v, want flag.ErrHelp", err)
	}
	for _, args := range [][]string{{"-unknown"}, {"-crypto-key"}} {
		if _, err := parseConfig(args); err == nil {
			t.Errorf("arguments %v returned no error", args)
		}
	}
}

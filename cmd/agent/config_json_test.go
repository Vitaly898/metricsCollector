package main

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const agentConfigJSON = `{
	"address": "file:8081",
	"grpc_address": "file:3200",
	"report_interval": "250ms",
	"poll_interval": "25ms",
	"key": "file-secret",
	"rate_limit": 3,
	"crypto_key": "file-key.pem"
}`

func clearAgentEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{"CONFIG", "ADDRESS", "GRPC_ADDRESS", "REPORT_INTERVAL", "POLL_INTERVAL", "KEY", "RATE_LIMIT", "CRYPTO_KEY"} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func writeAgentJSON(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "agent.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestAgentJSONSources(t *testing.T) {
	defaults := agentConfig{addr: "localhost:8080", reportInterval: 10 * time.Second, pollInterval: 2 * time.Second, rateLimit: 1}
	fileConfig := agentConfig{
		addr: "file:8081", grpcAddr: "file:3200", reportInterval: 250 * time.Millisecond, pollInterval: 25 * time.Millisecond,
		key: "file-secret", rateLimit: 3, cryptoKey: "file-key.pem",
	}
	flagConfig := agentConfig{addr: "flag:8082", grpcAddr: "flag:3201", reportInterval: 7 * time.Second, pollInterval: 3 * time.Second, key: "flag-secret", rateLimit: 2, cryptoKey: "flag-key.pem"}
	flagArgs := []string{"-a", "flag:8082", "-grpc-address", "flag:3201", "-r=7", "-p=3", "-k", "flag-secret", "-l=2", "-crypto-key", "flag-key.pem"}
	for _, tt := range []struct {
		name string
		json string
		args []string
		env  map[string]string
		want agentConfig
	}{
		{name: "all options from JSON", json: agentConfigJSON, want: fileConfig},
		{name: "flags override all file options", json: agentConfigJSON, args: flagArgs, want: flagConfig},
		{
			name: "environment overrides flags and file", json: agentConfigJSON, args: flagArgs,
			env:  map[string]string{"ADDRESS": "env:8083", "GRPC_ADDRESS": "env:3202", "REPORT_INTERVAL": "9", "POLL_INTERVAL": "4", "KEY": "env-secret", "RATE_LIMIT": "5", "CRYPTO_KEY": "env-key.pem"},
			want: agentConfig{addr: "env:8083", grpcAddr: "env:3202", reportInterval: 9 * time.Second, pollInterval: 4 * time.Second, key: "env-secret", rateLimit: 5, cryptoKey: "env-key.pem"},
		},
		{name: "omitted fields keep defaults", json: `{"key":"file-secret"}`, want: agentConfig{addr: defaults.addr, reportInterval: defaults.reportInterval, pollInterval: defaults.pollInterval, rateLimit: 1, key: "file-secret"}},
		{name: "empty object keeps defaults", json: `{}`, want: defaults},
		{
			name: "explicit default flags override file", json: agentConfigJSON,
			args: []string{"-a=localhost:8080", "-grpc-address=", "-r=10", "-p=2", "-k=", "-l=1", "-crypto-key="}, want: defaults,
		},
		{
			name: "file zero and empty values", json: `{"address":"","rate_limit":0,"key":"","crypto_key":""}`,
			want: agentConfig{reportInterval: 10 * time.Second, pollInterval: 2 * time.Second},
		},
		{
			name: "flag zero and empty values", json: agentConfigJSON, args: []string{"-a=", "-grpc-address=", "-l=0", "-k=", "-crypto-key="},
			want: agentConfig{reportInterval: 250 * time.Millisecond, pollInterval: 25 * time.Millisecond},
		},
		{
			name: "environment zero and empty values", json: agentConfigJSON, args: flagArgs,
			env:  map[string]string{"ADDRESS": "", "GRPC_ADDRESS": "", "RATE_LIMIT": "0", "KEY": "", "CRYPTO_KEY": ""},
			want: agentConfig{reportInterval: 7 * time.Second, pollInterval: 3 * time.Second},
		},
		{
			name: "invalid typed environment preserves file", json: agentConfigJSON,
			env: map[string]string{"REPORT_INTERVAL": "bad", "POLL_INTERVAL": "bad", "RATE_LIMIT": "bad"}, want: fileConfig,
		},
		{
			name: "overflowing environment preserves file", json: agentConfigJSON,
			env: map[string]string{"REPORT_INTERVAL": "9223372037", "POLL_INTERVAL": "-9223372037"}, want: fileConfig,
		},
		{
			name: "invalid typed environment preserves flags", json: agentConfigJSON, args: flagArgs,
			env: map[string]string{"REPORT_INTERVAL": "bad", "POLL_INTERVAL": "bad", "RATE_LIMIT": "bad"}, want: flagConfig,
		},
		{
			name: "duration units and fraction", json: `{"report_interval":"1m0.5s","poll_interval":"500us"}`,
			want: agentConfig{addr: defaults.addr, reportInterval: time.Minute + 500*time.Millisecond, pollInterval: 500 * time.Microsecond, rateLimit: 1},
		},
		{
			name: "validate durations after flag overrides", json: `{"report_interval":"0s","poll_interval":"-1s"}`, args: []string{"-r=10", "-p=2"}, want: defaults,
		},
		{
			name: "validate durations after environment overrides", json: `{"report_interval":"0s","poll_interval":"-1s"}`,
			env: map[string]string{"REPORT_INTERVAL": "10", "POLL_INTERVAL": "2"}, want: defaults,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearAgentEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			args := append([]string{"-c", writeAgentJSON(t, tt.json)}, tt.args...)
			got, err := parseConfig(args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestAgentConfigFileSelection(t *testing.T) {
	first := writeAgentJSON(t, `{"address":"first:8080"}`)
	second := writeAgentJSON(t, `{"address":"second:8080"}`)
	missing := filepath.Join(t.TempDir(), "missing.json")
	for _, tt := range []struct {
		name string
		args []string
		env  *string
		want string
	}{
		{name: "short flag", args: []string{"-c", first}, want: "first:8080"},
		{name: "long flag", args: []string{"-config", first}, want: "first:8080"},
		{name: "short equals flag", args: []string{"-c=" + first}, want: "first:8080"},
		{name: "long equals flag", args: []string{"-config=" + first}, want: "first:8080"},
		{name: "environment only", env: &first, want: "first:8080"},
		{name: "environment overrides flag", args: []string{"-c", first}, env: &second, want: "second:8080"},
		{name: "environment overrides missing file", args: []string{"-config", missing}, env: &second, want: "second:8080"},
		{name: "empty environment disables file", args: []string{"-c", missing}, env: new(""), want: "localhost:8080"},
		{name: "short alias last wins", args: []string{"-config", first, "-c", second}, want: "second:8080"},
		{name: "long alias last wins", args: []string{"-c", first, "-config", second}, want: "second:8080"},
		{name: "empty final alias disables file", args: []string{"-c", missing, "-config="}, want: "localhost:8080"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearAgentEnv(t)
			if tt.env != nil {
				t.Setenv("CONFIG", *tt.env)
			}
			cfg, err := parseConfig(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.addr != tt.want {
				t.Errorf("addr = %q, want %q", cfg.addr, tt.want)
			}
		})
	}
}

func TestAgentConfigJSONErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		json string
	}{
		{name: "empty file"},
		{name: "broken JSON", json: `{"address":`},
		{name: "unknown field", json: `{"poll_intervl":"1s"}`},
		{name: "wrong address type", json: `{"address":8080}`},
		{name: "wrong gRPC address type", json: `{"grpc_address":3200}`},
		{name: "wrong rate limit type", json: `{"rate_limit":1.5}`},
		{name: "numeric duration", json: `{"report_interval":1}`},
		{name: "invalid report duration", json: `{"report_interval":"later"}`},
		{name: "invalid poll duration", json: `{"poll_interval":"later"}`},
		{name: "overflowing report duration", json: `{"report_interval":"999999999999h"}`},
		{name: "overflowing poll duration", json: `{"poll_interval":"999999999999h"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearAgentEnv(t)
			path := writeAgentJSON(t, tt.json)
			if _, err := parseConfig([]string{"-c", path}); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("error = %v, want config path %q", err, path)
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		clearAgentEnv(t)
		_, err := parseConfig([]string{"-config", filepath.Join(t.TempDir(), "missing.json")})
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("error = %v, want os.ErrNotExist", err)
		}
	})
	t.Run("invalid flags", func(t *testing.T) {
		clearAgentEnv(t)
		for _, args := range [][]string{{"-c"}, {"-config"}, {"-r=0.5"}, {"-p=1s"}, {"-r=9223372037"}, {"-p=9223372037"}, {"unexpected"}} {
			if _, err := parseConfig(args); err == nil {
				t.Errorf("arguments %v returned no error", args)
			}
		}
	})
	t.Run("help does not read config", func(t *testing.T) {
		clearAgentEnv(t)
		t.Setenv("CONFIG", filepath.Join(t.TempDir(), "missing.json"))
		if _, err := parseConfig([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("help error = %v, want flag.ErrHelp", err)
		}
	})
}

func TestAgentRequiresPositiveIntervals(t *testing.T) {
	for _, name := range []string{"report_interval", "poll_interval"} {
		for _, value := range []string{"0s", "-1s"} {
			t.Run(name+"/"+value, func(t *testing.T) {
				clearAgentEnv(t)
				path := writeAgentJSON(t, `{"`+name+`":"`+value+`"}`)
				if _, err := parseConfig([]string{"-c", path}); err == nil || !strings.Contains(err.Error(), name) {
					t.Fatalf("error = %v, want invalid interval %s", err, name)
				}
			})
		}
	}
	t.Run("flags", func(t *testing.T) {
		clearAgentEnv(t)
		for _, args := range [][]string{{"-r=0"}, {"-p=0"}, {"-r=-1"}, {"-p=-1"}} {
			if _, err := parseConfig(args); err == nil {
				t.Errorf("arguments %v returned no error", args)
			}
		}
	})
	t.Run("environment", func(t *testing.T) {
		clearAgentEnv(t)
		t.Setenv("REPORT_INTERVAL", "0")
		if _, err := parseConfig(nil); err == nil {
			t.Fatal("zero REPORT_INTERVAL was accepted")
		}
		t.Setenv("REPORT_INTERVAL", "10")
		t.Setenv("POLL_INTERVAL", "-1")
		if _, err := parseConfig(nil); err == nil {
			t.Fatal("negative POLL_INTERVAL was accepted")
		}
	})
}

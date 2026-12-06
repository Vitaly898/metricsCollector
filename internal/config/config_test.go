package config

import (
	"testing"
	"time"
)

func TestParseDefaultValues(t *testing.T) {
	clearServerEnv(t)
	cfg, err := Parse(nil)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Addr != "localhost:8080" {
		t.Errorf("Addr = %q, want localhost:8080", cfg.Addr)
	}
	if cfg.StoreInterval != 300*time.Second {
		t.Errorf("StoreInterval = %v, want 300s", cfg.StoreInterval)
	}
	if cfg.FileStoragePath != "/tmp/metrics-db.json" {
		t.Errorf("FileStoragePath = %q, want /tmp/metrics-db.json", cfg.FileStoragePath)
	}
	if cfg.Restore != true {
		t.Errorf("Restore = %v, want true", cfg.Restore)
	}
}

func TestParseFlags(t *testing.T) {
	clearServerEnv(t)
	args := []string{
		"-a", "127.0.0.1:9090",
		"-i", "60",
		"-f", "/data/metrics.json",
		"-r=false",
	}
	cfg, err := Parse(args)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Addr != "127.0.0.1:9090" {
		t.Errorf("Addr = %q, want 127.0.0.1:9090", cfg.Addr)
	}
	if cfg.StoreInterval != 60*time.Second {
		t.Errorf("StoreInterval = %v, want 60s", cfg.StoreInterval)
	}
	if cfg.FileStoragePath != "/data/metrics.json" {
		t.Errorf("FileStoragePath = %q, want /data/metrics.json", cfg.FileStoragePath)
	}
	if cfg.Restore != false {
		t.Errorf("Restore = %v, want false", cfg.Restore)
	}
}

func TestParseEnvOverridesFlags(t *testing.T) {
	clearServerEnv(t)
	args := []string{
		"-a", "127.0.0.1:9090",
		"-i", "60",
		"-f", "/data/metrics.json",
		"-r=false",
	}
	t.Setenv("ADDRESS", "0.0.0.0:7777")
	t.Setenv("STORE_INTERVAL", "10")
	t.Setenv("FILE_STORAGE_PATH", "/env/metrics.json")
	t.Setenv("RESTORE", "true")

	cfg, err := Parse(args)
	if err != nil {
		t.Fatal(err)
	}

	if cfg.Addr != "0.0.0.0:7777" {
		t.Errorf("Addr = %q, want 0.0.0.0:7777", cfg.Addr)
	}
	if cfg.StoreInterval != 10*time.Second {
		t.Errorf("StoreInterval = %v, want 10s", cfg.StoreInterval)
	}
	if cfg.FileStoragePath != "/env/metrics.json" {
		t.Errorf("FileStoragePath = %q, want /env/metrics.json", cfg.FileStoragePath)
	}
	if cfg.Restore != true {
		t.Errorf("Restore = %v, want true", cfg.Restore)
	}
}

func TestParseAudit(t *testing.T) {
	tests := []struct {
		name     string
		args     []string
		env      map[string]string
		wantFile string
		wantURL  string
	}{
		{name: "disabled by default"},
		{
			name: "file flag only", args: []string{"--audit-file", "/tmp/audit.jsonl"},
			wantFile: "/tmp/audit.jsonl",
		},
		{
			name: "URL flag only", args: []string{"--audit-url", "http://localhost:9000/audit"},
			wantURL: "http://localhost:9000/audit",
		},
		{
			name: "both flags", args: []string{"--audit-file", "/tmp/audit.jsonl", "--audit-url", "http://localhost:9000/audit"},
			wantFile: "/tmp/audit.jsonl", wantURL: "http://localhost:9000/audit",
		},
		{
			name: "file environment only", env: map[string]string{"AUDIT_FILE": "/env/audit.jsonl"},
			wantFile: "/env/audit.jsonl",
		},
		{
			name: "URL environment only", env: map[string]string{"AUDIT_URL": "https://example.com/audit"},
			wantURL: "https://example.com/audit",
		},
		{
			name:     "environment overrides flags",
			args:     []string{"--audit-file", "/tmp/audit.jsonl", "--audit-url", "http://localhost:9000/audit"},
			env:      map[string]string{"AUDIT_FILE": "/env/audit.jsonl", "AUDIT_URL": "https://example.com/audit"},
			wantFile: "/env/audit.jsonl", wantURL: "https://example.com/audit",
		},
		{
			name: "empty environment disables both receivers",
			args: []string{"--audit-file", "/tmp/audit.jsonl", "--audit-url", "http://localhost:9000/audit"},
			env:  map[string]string{"AUDIT_FILE": "", "AUDIT_URL": ""},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			cfg, err := Parse(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.AuditFile != tt.wantFile || cfg.AuditURL != tt.wantURL {
				t.Errorf("audit config = (%q, %q), want (%q, %q)", cfg.AuditFile, cfg.AuditURL, tt.wantFile, tt.wantURL)
			}
		})
	}
}

func TestParseCryptoKey(t *testing.T) {
	tests := []struct {
		name string
		args []string
		env  *string
		want string
	}{
		{name: "disabled by default"},
		{name: "flag", args: []string{"-crypto-key", "private.pem"}, want: "private.pem"},
		{name: "environment", env: new("env.pem"), want: "env.pem"},
		{name: "environment overrides flag", args: []string{"-crypto-key=private.pem"}, env: new("env.pem"), want: "env.pem"},
		{name: "empty environment disables encryption", args: []string{"-crypto-key=private.pem"}, env: new("")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			if tt.env != nil {
				t.Setenv("CRYPTO_KEY", *tt.env)
			}
			cfg, err := Parse(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if got := cfg.CryptoKey; got != tt.want {
				t.Errorf("CryptoKey = %q, want %q", got, tt.want)
			}
		})
	}
}

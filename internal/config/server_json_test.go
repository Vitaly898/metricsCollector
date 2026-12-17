package config

import (
	"errors"
	"flag"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const serverConfigJSON = `{
	"address": "file:8081",
	"grpc_address": "file:3200",
	"restore": false,
	"store_interval": "500ms",
	"store_file": "file.db",
	"database_dsn": "file-dsn",
	"key": "file-secret",
	"crypto_key": "file-key.pem",
	"audit_file": "file-audit.jsonl",
	"audit_url": "http://file/audit"
}`

func clearServerEnv(t *testing.T) {
	t.Helper()
	for _, key := range []string{
		"CONFIG", "ADDRESS", "GRPC_ADDRESS", "STORE_INTERVAL", "STORE_FILE", "FILE_STORAGE_PATH",
		"RESTORE", "DATABASE_DSN", "KEY", "CRYPTO_KEY", "TRUSTED_SUBNET", "AUDIT_FILE", "AUDIT_URL",
	} {
		t.Setenv(key, "")
		if err := os.Unsetenv(key); err != nil {
			t.Fatal(err)
		}
	}
}

func writeServerJSON(t *testing.T, data string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestServerJSONSources(t *testing.T) {
	fileConfig := Config{
		Addr: "file:8081", GRPCAddr: "file:3200", Restore: false, StoreInterval: 500 * time.Millisecond,
		FileStoragePath: "file.db", DatabaseDSN: "file-dsn", Key: "file-secret",
		CryptoKey: "file-key.pem", AuditFile: "file-audit.jsonl", AuditURL: "http://file/audit",
	}
	flagConfig := Config{
		Addr: "flag:8082", GRPCAddr: "flag:3201", Restore: true, StoreInterval: 7 * time.Second,
		FileStoragePath: "flag.db", DatabaseDSN: "flag-dsn", Key: "flag-secret",
		CryptoKey: "flag-key.pem", AuditFile: "flag-audit.jsonl", AuditURL: "http://flag/audit",
	}
	flagArgs := []string{
		"-grpc-address", "flag:3201",
		"-a", "flag:8082", "-r=true", "-i", "7", "-f", "flag.db", "-d", "flag-dsn",
		"-k", "flag-secret", "-crypto-key", "flag-key.pem", "-audit-file", "flag-audit.jsonl", "-audit-url", "http://flag/audit",
	}
	tests := []struct {
		name string
		json string
		args []string
		env  map[string]string
		want Config
	}{
		{name: "all options from JSON", json: serverConfigJSON, want: fileConfig},
		{name: "flags override all file options", json: serverConfigJSON, args: flagArgs, want: flagConfig},
		{
			name: "environment overrides flags and file", json: serverConfigJSON, args: flagArgs,
			env: map[string]string{
				"ADDRESS": "env:8083", "GRPC_ADDRESS": "env:3202", "RESTORE": "false", "STORE_INTERVAL": "9", "STORE_FILE": "env.db",
				"DATABASE_DSN": "env-dsn", "KEY": "env-secret", "CRYPTO_KEY": "env-key.pem",
				"AUDIT_FILE": "env-audit.jsonl", "AUDIT_URL": "http://env/audit",
			},
			want: Config{
				Addr: "env:8083", GRPCAddr: "env:3202", Restore: false, StoreInterval: 9 * time.Second,
				FileStoragePath: "env.db", DatabaseDSN: "env-dsn", Key: "env-secret",
				CryptoKey: "env-key.pem", AuditFile: "env-audit.jsonl", AuditURL: "http://env/audit",
			},
		},
		{
			name: "omitted fields keep defaults", json: `{"key":"file-secret"}`,
			want: Config{Addr: "localhost:8080", Restore: true, StoreInterval: 300 * time.Second, FileStoragePath: "/tmp/metrics-db.json", Key: "file-secret"},
		},
		{
			name: "empty object keeps defaults", json: `{}`,
			want: Config{Addr: "localhost:8080", Restore: true, StoreInterval: 300 * time.Second, FileStoragePath: "/tmp/metrics-db.json"},
		},
		{
			name: "explicit default flags override file", json: serverConfigJSON,
			args: []string{
				"-grpc-address=",
				"-a=localhost:8080", "-r=true", "-i=300", "-f=/tmp/metrics-db.json", "-d=", "-k=",
				"-crypto-key=", "-audit-file=", "-audit-url=",
			},
			want: Config{Addr: "localhost:8080", Restore: true, StoreInterval: 300 * time.Second, FileStoragePath: "/tmp/metrics-db.json"},
		},
		{
			name: "file false zero and empty values", json: `{"address":"","restore":false,"store_interval":"0s","store_file":""}`,
			want: Config{},
		},
		{
			name: "flag false zero and empty values", json: serverConfigJSON,
			args: []string{"-a=", "-grpc-address=", "-r=false", "-i=0", "-f=", "-d=", "-k=", "-crypto-key=", "-audit-file=", "-audit-url="},
			want: Config{},
		},
		{
			name: "environment false zero and empty values", json: serverConfigJSON, args: flagArgs,
			env: map[string]string{
				"ADDRESS": "", "GRPC_ADDRESS": "", "RESTORE": "false", "STORE_INTERVAL": "0", "STORE_FILE": "", "DATABASE_DSN": "",
				"KEY": "", "CRYPTO_KEY": "", "AUDIT_FILE": "", "AUDIT_URL": "",
			},
			want: Config{},
		},
		{
			name: "invalid typed environment preserves file", json: serverConfigJSON,
			env: map[string]string{"STORE_INTERVAL": "bad", "RESTORE": "bad"}, want: fileConfig,
		},
		{
			name: "overflowing environment preserves file", json: serverConfigJSON,
			env: map[string]string{"STORE_INTERVAL": "9223372037"}, want: fileConfig,
		},
		{
			name: "invalid typed environment preserves flags", json: serverConfigJSON, args: flagArgs,
			env: map[string]string{"STORE_INTERVAL": "bad", "RESTORE": "bad"}, want: flagConfig,
		},
		{
			name: "duration units and fraction", json: `{"store_interval":"1m0.5s"}`,
			want: Config{Addr: "localhost:8080", Restore: true, StoreInterval: time.Minute + 500*time.Millisecond, FileStoragePath: "/tmp/metrics-db.json"},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			path := writeServerJSON(t, tt.json)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			args := append([]string{"-c", path}, tt.args...)
			got, err := Parse(args)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("config = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestServerConfigFileSelection(t *testing.T) {
	first := writeServerJSON(t, `{"address":"first:8080"}`)
	second := writeServerJSON(t, `{"address":"second:8080"}`)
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
			clearServerEnv(t)
			if tt.env != nil {
				t.Setenv("CONFIG", *tt.env)
			}
			cfg, err := Parse(tt.args)
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Addr != tt.want {
				t.Errorf("Addr = %q, want %q", cfg.Addr, tt.want)
			}
		})
	}
}

func TestServerStoreFileEnvironmentAliases(t *testing.T) {
	for _, tt := range []struct {
		name string
		env  map[string]string
		want string
	}{
		{name: "legacy name", env: map[string]string{"FILE_STORAGE_PATH": "legacy.db"}, want: "legacy.db"},
		{name: "task name", env: map[string]string{"STORE_FILE": "task.db"}, want: "task.db"},
		{name: "task name wins", env: map[string]string{"FILE_STORAGE_PATH": "legacy.db", "STORE_FILE": "task.db"}, want: "task.db"},
		{name: "empty task name wins", env: map[string]string{"FILE_STORAGE_PATH": "legacy.db", "STORE_FILE": ""}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			for key, value := range tt.env {
				t.Setenv(key, value)
			}
			cfg, err := Parse([]string{"-c", writeServerJSON(t, `{"store_file":"file.db"}`), "-f", "flag.db"})
			if err != nil {
				t.Fatal(err)
			}
			if cfg.FileStoragePath != tt.want {
				t.Errorf("FileStoragePath = %q, want %q", cfg.FileStoragePath, tt.want)
			}
		})
	}
}

func TestServerConfigErrors(t *testing.T) {
	for _, tt := range []struct {
		name string
		json string
	}{
		{name: "empty file"},
		{name: "broken JSON", json: `{"address":`},
		{name: "array", json: `[]`},
		{name: "null", json: `null`},
		{name: "string", json: `"config"`},
		{name: "wrong string type", json: `{"address":8080}`},
		{name: "wrong gRPC address type", json: `{"grpc_address":3200}`},
		{name: "wrong subnet type", json: `{"trusted_subnet":24}`},
		{name: "wrong bool type", json: `{"restore":"false"}`},
		{name: "numeric duration", json: `{"store_interval":1}`},
		{name: "empty duration", json: `{"store_interval":""}`},
		{name: "invalid duration", json: `{"store_interval":"later"}`},
		{name: "overflowing duration", json: `{"store_interval":"999999999999h"}`},
		{name: "unknown field", json: `{"store_intervl":"1s"}`},
		{name: "two objects", json: `{} {}`},
		{name: "trailing garbage", json: `{} garbage`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			path := writeServerJSON(t, tt.json)
			if _, err := Parse([]string{"-c", path}); err == nil || !strings.Contains(err.Error(), path) {
				t.Fatalf("error = %v, want config path %q", err, path)
			}
		})
	}
	t.Run("missing file", func(t *testing.T) {
		clearServerEnv(t)
		_, err := Parse([]string{"-config", filepath.Join(t.TempDir(), "missing.json")})
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("error = %v, want os.ErrNotExist", err)
		}
	})
	t.Run("flag errors", func(t *testing.T) {
		clearServerEnv(t)
		for _, args := range [][]string{{"-c"}, {"-config"}, {"-unknown"}, {"-i=0.5"}, {"-i=1s"}, {"-i=9223372037"}, {"unexpected"}} {
			if _, err := Parse(args); err == nil {
				t.Errorf("arguments %v returned no error", args)
			}
		}
	})
	t.Run("help does not read config", func(t *testing.T) {
		clearServerEnv(t)
		t.Setenv("CONFIG", filepath.Join(t.TempDir(), "missing.json"))
		if _, err := Parse([]string{"-h"}); !errors.Is(err, flag.ErrHelp) {
			t.Fatalf("help error = %v, want flag.ErrHelp", err)
		}
	})
}

package config

import (
	"strings"
	"testing"
)

func TestParseTrustedSubnet(t *testing.T) {
	for _, tt := range []struct {
		name    string
		json    string
		args    []string
		env     *string
		want    string
		wantErr bool
	}{
		{name: "disabled by default"},
		{name: "JSON", json: `{"trusted_subnet":"192.168.1.0/24"}`, want: "192.168.1.0/24"},
		{name: "flag", args: []string{"-t", "10.0.0.0/8"}, want: "10.0.0.0/8"},
		{name: "environment", env: new("172.16.0.0/12"), want: "172.16.0.0/12"},
		{
			name: "flag overrides JSON", json: `{"trusted_subnet":"192.168.1.0/24"}`,
			args: []string{"-t=10.0.0.0/8"}, want: "10.0.0.0/8",
		},
		{
			name: "environment overrides flag and JSON", json: `{"trusted_subnet":"192.168.1.0/24"}`,
			args: []string{"-t=10.0.0.0/8"}, env: new("172.16.0.0/12"), want: "172.16.0.0/12",
		},
		{name: "empty JSON disables restriction", json: `{"trusted_subnet":""}`},
		{name: "empty flag overrides JSON", json: `{"trusted_subnet":"192.168.1.0/24"}`, args: []string{"-t="}},
		{
			name: "empty environment overrides flag and JSON", json: `{"trusted_subnet":"192.168.1.0/24"}`,
			args: []string{"-t=10.0.0.0/8"}, env: new(""),
		},
		{name: "IPv6", json: `{"trusted_subnet":"2001:db8::/32"}`, want: "2001:db8::/32"},
		{name: "IPv4 single host", args: []string{"-t=127.0.0.1/32"}, want: "127.0.0.1/32"},
		{name: "IPv6 single host", env: new("::1/128"), want: "::1/128"},
		{name: "all IPv4 addresses", args: []string{"-t=0.0.0.0/0"}, want: "0.0.0.0/0"},
		{name: "all IPv6 addresses", args: []string{"-t=::/0"}, want: "::/0"},
		{name: "invalid JSON CIDR", json: `{"trusted_subnet":"invalid"}`, wantErr: true},
		{name: "missing prefix", args: []string{"-t=192.168.1.1"}, wantErr: true},
		{name: "invalid IPv4 prefix", env: new("192.168.1.0/33"), wantErr: true},
		{name: "invalid IPv6 prefix", args: []string{"-t=2001:db8::/129"}, wantErr: true},
		{
			name: "invalid environment overrides valid flag", args: []string{"-t=10.0.0.0/8"},
			env: new("invalid"), wantErr: true,
		},
		{
			name: "valid flag overrides invalid JSON", json: `{"trusted_subnet":"invalid"}`,
			args: []string{"-t=10.0.0.0/8"}, want: "10.0.0.0/8",
		},
		{
			name: "valid environment overrides invalid flag", args: []string{"-t=invalid"},
			env: new("172.16.0.0/12"), want: "172.16.0.0/12",
		},
		{
			name: "empty environment overrides invalid sources", json: `{"trusted_subnet":"invalid"}`,
			args: []string{"-t=invalid"}, env: new(""),
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			clearServerEnv(t)
			var args []string
			if tt.json != "" {
				args = append(args, "-c", writeServerJSON(t, tt.json))
			}
			args = append(args, tt.args...)
			if tt.env != nil {
				t.Setenv("TRUSTED_SUBNET", *tt.env)
			}
			cfg, err := Parse(args)
			if tt.wantErr {
				if err == nil || !strings.Contains(err.Error(), "trusted_subnet") {
					t.Fatalf("error = %v, want trusted_subnet validation error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.TrustedSubnet != tt.want {
				t.Errorf("TrustedSubnet = %q, want %q", cfg.TrustedSubnet, tt.want)
			}
		})
	}
}

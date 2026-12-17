package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestTrustedSubnetMiddleware(t *testing.T) {
	for _, tt := range []struct {
		name    string
		subnet  string
		ips     []string
		allowed bool
	}{
		{name: "disabled without header", allowed: true},
		{name: "disabled with invalid header", ips: []string{"invalid"}, allowed: true},
		{name: "disabled with multiple headers", ips: []string{"192.168.1.2", "203.0.113.1"}, allowed: true},
		{name: "IPv4 in subnet", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42"}, allowed: true},
		{name: "IPv4 outside subnet", subnet: "192.168.1.0/24", ips: []string{"192.168.2.42"}},
		{name: "IPv4 lower boundary", subnet: "192.168.1.0/24", ips: []string{"192.168.1.0"}, allowed: true},
		{name: "IPv4 upper boundary", subnet: "192.168.1.0/24", ips: []string{"192.168.1.255"}, allowed: true},
		{name: "host bits in CIDR", subnet: "192.168.1.42/24", ips: []string{"192.168.1.1"}, allowed: true},
		{name: "IPv4 single host", subnet: "192.168.1.42/32", ips: []string{"192.168.1.42"}, allowed: true},
		{name: "IPv4 other host", subnet: "192.168.1.42/32", ips: []string{"192.168.1.43"}},
		{name: "all IPv4", subnet: "0.0.0.0/0", ips: []string{"203.0.113.1"}, allowed: true},
		{name: "IPv6 in subnet", subnet: "2001:db8::/32", ips: []string{"2001:db8:abcd::1"}, allowed: true},
		{name: "IPv6 outside subnet", subnet: "2001:db8::/32", ips: []string{"2001:db9::1"}},
		{name: "IPv6 lower boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::"}, allowed: true},
		{name: "IPv6 upper boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::3"}, allowed: true},
		{name: "IPv6 past boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::4"}},
		{name: "IPv6 single host", subnet: "::1/128", ips: []string{"::1"}, allowed: true},
		{name: "IPv6 other host", subnet: "::1/128", ips: []string{"::2"}},
		{name: "all IPv6", subnet: "::/0", ips: []string{"2001:db8::1"}, allowed: true},
		{name: "IPv4 in IPv6 notation", subnet: "192.168.1.0/24", ips: []string{"::ffff:192.168.1.42"}, allowed: true},
		{name: "IPv6 against IPv4 subnet", subnet: "192.168.1.0/24", ips: []string{"::1"}},
		{name: "missing header", subnet: "192.168.1.0/24"},
		{name: "empty header", subnet: "192.168.1.0/24", ips: []string{""}},
		{name: "invalid IP", subnet: "192.168.1.0/24", ips: []string{"invalid"}},
		{name: "IPv4 with port", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42:1234"}},
		{name: "IPv6 with port", subnet: "2001:db8::/32", ips: []string{"[2001:db8::1]:1234"}},
		{name: "comma separated IPs", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42, 203.0.113.1"}},
		{name: "multiple headers", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42", "203.0.113.1"}},
		{name: "invalid subnet", subnet: "invalid", ips: []string{"192.168.1.42"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusNoContent)
			})
			req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
			req.RemoteAddr = "192.168.1.42:1234"
			req.Header.Set("X-Forwarded-For", "192.168.1.42")
			for _, ip := range tt.ips {
				req.Header.Add("X-Real-IP", ip)
			}
			rec := httptest.NewRecorder()
			TrustedSubnetMiddleware(tt.subnet)(next).ServeHTTP(rec, req)
			wantStatus := http.StatusForbidden
			if tt.allowed {
				wantStatus = http.StatusNoContent
			}
			if rec.Code != wantStatus || called != tt.allowed {
				t.Fatalf("status = %d, next called = %v; want %d, %v", rec.Code, called, wantStatus, tt.allowed)
			}
		})
	}
}

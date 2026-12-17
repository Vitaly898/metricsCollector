package middleware

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func TestTrustedSubnetUnaryInterceptor(t *testing.T) {
	for _, tt := range []struct {
		name    string
		subnet  string
		ips     []string
		allowed bool
	}{
		{name: "disabled without metadata", allowed: true},
		{name: "disabled with invalid IP", ips: []string{"invalid"}, allowed: true},
		{name: "disabled with multiple IPs", ips: []string{"192.168.1.1", "203.0.113.1"}, allowed: true},
		{name: "IPv4 in subnet", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42"}, allowed: true},
		{name: "IPv4 outside subnet", subnet: "192.168.1.0/24", ips: []string{"192.168.2.42"}},
		{name: "IPv4 lower boundary", subnet: "192.168.1.0/24", ips: []string{"192.168.1.0"}, allowed: true},
		{name: "IPv4 upper boundary", subnet: "192.168.1.0/24", ips: []string{"192.168.1.255"}, allowed: true},
		{name: "IPv4 single host", subnet: "192.168.1.42/32", ips: []string{"192.168.1.42"}, allowed: true},
		{name: "IPv4 other host", subnet: "192.168.1.42/32", ips: []string{"192.168.1.43"}},
		{name: "IPv4 in IPv6 notation", subnet: "192.168.1.0/24", ips: []string{"::ffff:192.168.1.42"}, allowed: true},
		{name: "all IPv4", subnet: "0.0.0.0/0", ips: []string{"203.0.113.1"}, allowed: true},
		{name: "IPv6 in subnet", subnet: "2001:db8::/32", ips: []string{"2001:db8:abcd::1"}, allowed: true},
		{name: "IPv6 outside subnet", subnet: "2001:db8::/32", ips: []string{"2001:db9::1"}},
		{name: "IPv6 lower boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::"}, allowed: true},
		{name: "IPv6 upper boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::3"}, allowed: true},
		{name: "IPv6 past boundary", subnet: "2001:db8::/126", ips: []string{"2001:db8::4"}},
		{name: "IPv6 single host", subnet: "::1/128", ips: []string{"::1"}, allowed: true},
		{name: "IPv6 other host", subnet: "::1/128", ips: []string{"::2"}},
		{name: "all IPv6", subnet: "::/0", ips: []string{"2001:db8::1"}, allowed: true},
		{name: "missing metadata", subnet: "192.168.1.0/24"},
		{name: "empty IP", subnet: "192.168.1.0/24", ips: []string{""}},
		{name: "invalid IP", subnet: "192.168.1.0/24", ips: []string{"invalid"}},
		{name: "IP with port", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42:1234"}},
		{name: "comma separated IPs", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42, 203.0.113.1"}},
		{name: "multiple IPs", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42", "203.0.113.1"}},
		{name: "invalid subnet", subnet: "invalid", ips: []string{"192.168.1.42"}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := peer.NewContext(context.Background(), &peer.Peer{
				Addr: &net.TCPAddr{IP: net.ParseIP("192.168.1.42"), Port: 1234},
			})
			md := metadata.Pairs("x-forwarded-for", "192.168.1.42")
			for _, ip := range tt.ips {
				md.Append("x-real-ip", ip)
			}
			ctx = metadata.NewIncomingContext(ctx, md)
			called := false
			request := new(int)
			response := new(int)
			next := func(gotCtx context.Context, gotRequest any) (any, error) {
				called = true
				if gotCtx != ctx || gotRequest != request {
					t.Error("interceptor changed context or request")
				}
				return response, nil
			}
			got, err := TrustedSubnetUnaryInterceptor(tt.subnet)(ctx, request, &grpc.UnaryServerInfo{}, next)
			if tt.allowed {
				if err != nil || !called || got != response {
					t.Fatalf("response = %v, error = %v, called = %v; want original response, nil, true", got, err, called)
				}
			} else if status.Code(err) != codes.PermissionDenied || called || got != nil {
				t.Fatalf("response = %v, error = %v, called = %v; want nil, PermissionDenied, false", got, err, called)
			}
		})
	}
}

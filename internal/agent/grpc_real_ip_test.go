package agent

import (
	"context"
	"net"
	"testing"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

func TestGRPCRealIPMetadata(t *testing.T) {
	for _, tt := range []struct {
		name string
		peer *peer.Peer
		want string
	}{
		{name: "IPv4", peer: &peer.Peer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("192.168.1.42"), Port: 1234}}, want: "192.168.1.42"},
		{name: "IPv6", peer: &peer.Peer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 1234}}, want: "2001:db8::1"},
		{name: "IPv6 zone omitted", peer: &peer.Peer{LocalAddr: &net.TCPAddr{IP: net.ParseIP("fe80::1"), Zone: "en0", Port: 1234}}, want: "fe80::1"},
		{name: "missing peer"},
		{name: "missing local address", peer: &peer.Peer{}},
		{name: "missing IP", peer: &peer.Peer{LocalAddr: &net.TCPAddr{Port: 1234}}},
		{name: "unspecified IP", peer: &peer.Peer{LocalAddr: &net.TCPAddr{IP: net.IPv4zero}}},
		{name: "non TCP address", peer: &peer.Peer{LocalAddr: &net.UDPAddr{IP: net.ParseIP("192.168.1.42"), Port: 1234}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := context.Background()
			if tt.peer != nil {
				ctx = peer.NewContext(ctx, tt.peer)
			}
			md, err := (grpcRealIPMetadata{}).GetRequestMetadata(ctx)
			if tt.want == "" {
				if md != nil || status.Code(err) != codes.Internal {
					t.Fatalf("metadata = %v, error = %v; want nil, Internal", md, err)
				}
			} else if err != nil || len(md) != 1 || md["x-real-ip"] != tt.want {
				t.Fatalf("metadata = %v, error = %v; want x-real-ip=%q, nil", md, err, tt.want)
			}
		})
	}
}

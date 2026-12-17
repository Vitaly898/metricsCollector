package agent

import (
	"context"
	"net"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"
)

type grpcRealIPMetadata struct{}

// gRPC invokes GetRequestMetadata after choosing the connection and attaching its peer.
func (grpcRealIPMetadata) GetRequestMetadata(ctx context.Context, _ ...string) (map[string]string, error) {
	connection, ok := peer.FromContext(ctx)
	if !ok || connection == nil {
		return nil, status.Error(codes.Internal, "gRPC connection has no local IP")
	}
	addr, ok := connection.LocalAddr.(*net.TCPAddr)
	if !ok || addr == nil || addr.IP.To16() == nil || addr.IP.IsUnspecified() {
		return nil, status.Error(codes.Internal, "gRPC connection has no local IP")
	}
	return map[string]string{"x-real-ip": addr.IP.String()}, nil
}

func (grpcRealIPMetadata) RequireTransportSecurity() bool { return false }

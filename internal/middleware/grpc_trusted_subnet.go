package middleware

import (
	"context"
	"net"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

// TrustedSubnetUnaryInterceptor проверяет единственный IP из metadata x-real-ip по CIDR.
// Пустая trustedSubnet отключает проверку. Отсутствующий, неверный или чужой IP,
// несколько значений и некорректный CIDR дают PermissionDenied без вызова handler.
func TrustedSubnetUnaryInterceptor(trustedSubnet string) grpc.UnaryServerInterceptor {
	_, subnet, parseErr := net.ParseCIDR(trustedSubnet)
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if trustedSubnet != "" {
			md, _ := metadata.FromIncomingContext(ctx)
			values := md.Get("x-real-ip")
			if parseErr != nil || len(values) != 1 || !subnet.Contains(net.ParseIP(values[0])) {
				return nil, status.Error(codes.PermissionDenied, "agent IP is not trusted")
			}
		}
		return handler(ctx, req)
	}
}

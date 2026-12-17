package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/status"

	"github.com/Vitaly898/metricsCollector/internal/config"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	"github.com/Vitaly898/metricsCollector/internal/middleware"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
)

// GRPCServer управляет TCP-приёмником gRPC-сервиса Metrics.
type GRPCServer struct {
	listener net.Listener
	server   *grpc.Server
}

// NewGRPC резервирует непустой cfg.GRPCAddr и регистрирует сервис Metrics.
// store и zapLogger должны быть заданы; nil publisher отключает аудит.
// Обработка RPC начинается в Run. Созданный сервер нужно остановить через Stop.
func NewGRPC(cfg config.Config, store handler.MetricsStorage, zapLogger *zap.Logger, publisher handler.AuditPublisher) (*GRPCServer, error) {
	if cfg.GRPCAddr == "" {
		return nil, errors.New("gRPC listen address is required")
	}
	listener, err := net.Listen("tcp", cfg.GRPCAddr)
	if err != nil {
		return nil, fmt.Errorf("listen gRPC on %q: %w", cfg.GRPCAddr, err)
	}
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(
		grpcRequestLogger(zapLogger),
		middleware.TrustedSubnetUnaryInterceptor(cfg.TrustedSubnet),
	))
	metricsproto.RegisterMetricsServer(srv, NewMetricsService(store, zapLogger, publisher))
	return &GRPCServer{listener: listener, server: srv}, nil
}

// Run принимает RPC и блокирует выполнение до остановки или ошибки приёма.
// При штатной остановке, в том числе до начала Run, возвращает nil.
func (s *GRPCServer) Run() error {
	err := s.server.Serve(s.listener)
	if errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}

// Stop прекращает приём новых RPC и дожидается активных запросов вместе с аудитом.
// Ожидание не ограничено таймаутом; context нужен для общего интерфейса транспортов.
// Допускается вызов до Run и повторная остановка.
func (s *GRPCServer) Stop(_ context.Context) error {
	s.server.GracefulStop()
	if err := s.listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}
	return nil
}

func grpcRequestLogger(logger *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		started := time.Now()
		response, err := next(ctx, req)
		logger.Info("RPC handled",
			zap.String("method", info.FullMethod),
			zap.String("code", status.Code(err).String()),
			zap.Duration("duration", time.Since(started)),
		)
		return response, err
	}
}

package server

import (
	"context"
	"math"
	"net"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	models "github.com/Vitaly898/metricsCollector/internal/model"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
)

// MetricsService принимает protobuf-батчи через gRPC-сервис metrics.Metrics.
type MetricsService struct {
	metricsproto.UnimplementedMetricsServer
	store     handler.MetricsStorage
	logger    *zap.Logger
	publisher handler.AuditPublisher
}

// NewMetricsService создаёт сервис записи метрик; store и zapLogger должны быть заданы.
// nil publisher отключает аудит. Проверка доверенной подсети подключается interceptor-ом.
func NewMetricsService(store handler.MetricsStorage, zapLogger *zap.Logger, publisher handler.AuditPublisher) *MetricsService {
	return &MetricsService{store: store, logger: zapLogger, publisher: publisher}
}

// UpdateMetrics проверяет весь батч перед единственным вызовом пакетной записи.
// Пустой батч и нулевые значения допустимы. Неверные метрики дают InvalidArgument,
// ошибки хранилища — Internal. После успешной записи публикуется одно событие аудита.
func (s *MetricsService) UpdateMetrics(ctx context.Context, req *metricsproto.UpdateMetricsRequest) (*metricsproto.UpdateMetricsResponse, error) {
	if err := ctx.Err(); err != nil {
		return nil, status.FromContextError(err).Err()
	}
	if req == nil {
		return nil, status.Error(codes.InvalidArgument, "request is required")
	}
	metrics := make([]models.Metrics, len(req.Metrics))
	for i, metric := range req.Metrics {
		if metric == nil || metric.Id == "" {
			return nil, status.Errorf(codes.InvalidArgument, "metric %d: id is required", i)
		}
		metrics[i].ID = metric.Id
		switch metric.Type {
		case metricsproto.Metric_GAUGE:
			if math.IsNaN(metric.Value) || math.IsInf(metric.Value, 0) {
				return nil, status.Errorf(codes.InvalidArgument, "metric %d: value must be finite", i)
			}
			metrics[i].MType = models.Gauge
			metrics[i].Value = new(metric.Value)
		case metricsproto.Metric_COUNTER:
			metrics[i].MType = models.Counter
			metrics[i].Delta = new(metric.Delta)
		default:
			return nil, status.Errorf(codes.InvalidArgument, "metric %d: unsupported type", i)
		}
	}
	if err := s.store.UpdateMetrics(metrics); err != nil {
		s.logger.Error("Failed to update gRPC metrics batch", zap.Error(err))
		return nil, status.Error(codes.Internal, "failed to update metrics")
	}
	s.publishGRPCAudit(ctx, metrics)
	return &metricsproto.UpdateMetricsResponse{}, nil
}

func (s *MetricsService) publishGRPCAudit(ctx context.Context, metrics []models.Metrics) {
	if s.publisher == nil {
		return
	}
	names := make([]string, len(metrics))
	for i, metric := range metrics {
		names[i] = metric.ID
	}
	event := audit.Event{Timestamp: time.Now().Unix(), Metrics: names}
	if client, ok := peer.FromContext(ctx); ok && client.Addr != nil {
		ip, _, err := net.SplitHostPort(client.Addr.String())
		if err != nil {
			ip = client.Addr.String()
		}
		event.IPAddress = ip
	}
	if err := s.publisher.Publish(ctx, event); err != nil {
		s.logger.Error("Failed to publish gRPC audit event", zap.Error(err))
	}
}

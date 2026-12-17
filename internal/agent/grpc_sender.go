package agent

import (
	"context"
	"fmt"
	"math"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	models "github.com/Vitaly898/metricsCollector/internal/model"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
)

// GRPCSender отправляет protobuf-батчи через metrics.Metrics/UpdateMetrics.
// Создаётся через NewGRPCSender и допускает параллельные отправки.
type GRPCSender struct {
	conn   *grpc.ClientConn
	client metricsproto.MetricsClient
}

// NewGRPCSender создаёт gRPC-отправитель без TLS с metadata x-real-ip.
// address — непустой gRPC target; соединение устанавливается при первой отправке.
// IP определяется по локальному адресу соединения для каждого RPC.
func NewGRPCSender(address string) (*GRPCSender, error) {
	if address == "" {
		return nil, fmt.Errorf("gRPC server address is required")
	}
	conn, err := grpc.NewClient(address,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithPerRPCCredentials(grpcRealIPMetadata{}),
		// Counters are not idempotent: a handled RPC must not be replayed by a retry policy.
		grpc.WithDisableRetry(),
	)
	if err != nil {
		return nil, fmt.Errorf("create gRPC client: %w", err)
	}
	return &GRPCSender{conn: conn, client: metricsproto.NewMetricsClient(conn)}, nil
}

// SendBatch преобразует metrics в один UpdateMetricsRequest и ожидает подтверждения.
// При ошибке учёт неотправленного PollCount выполняет Agent. pollCount передаётся
// для общего интерфейса; приращение счётчика уже содержится в metrics.
// Активный RPC не отменяется сигналом остановки агента.
func (s *GRPCSender) SendBatch(metrics []models.Metrics, _ int64) error {
	if len(metrics) == 0 {
		return nil
	}
	req := &metricsproto.UpdateMetricsRequest{Metrics: make([]*metricsproto.Metric, len(metrics))}
	for i, metric := range metrics {
		if metric.ID == "" {
			return status.Errorf(codes.InvalidArgument, "metric %d: id is required", i)
		}
		converted := &metricsproto.Metric{Id: metric.ID}
		switch metric.MType {
		case models.Gauge:
			if metric.Value == nil || math.IsNaN(*metric.Value) || math.IsInf(*metric.Value, 0) {
				return status.Errorf(codes.InvalidArgument, "metric %d: finite value is required", i)
			}
			converted.Type = metricsproto.Metric_GAUGE
			converted.Value = *metric.Value
		case models.Counter:
			if metric.Delta == nil {
				return status.Errorf(codes.InvalidArgument, "metric %d: delta is required", i)
			}
			converted.Type = metricsproto.Metric_COUNTER
			converted.Delta = *metric.Delta
		default:
			return status.Errorf(codes.InvalidArgument, "metric %d: unsupported type", i)
		}
		req.Metrics[i] = converted
	}
	if _, err := s.client.UpdateMetrics(context.Background(), req); err != nil {
		return fmt.Errorf("send gRPC metrics: %w", err)
	}
	return nil
}

// Close закрывает клиентское соединение. Вызывается после завершения Agent.Run,
// чтобы финальная отправка завершилась до закрытия транспорта.
func (s *GRPCSender) Close() error {
	return s.conn.Close()
}

package agent

import (
	"context"
	"math"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	models "github.com/Vitaly898/metricsCollector/internal/model"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
)

type grpcMetricsClientFunc func(context.Context, *metricsproto.UpdateMetricsRequest, ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error)

func (f grpcMetricsClientFunc) UpdateMetrics(ctx context.Context, request *metricsproto.UpdateMetricsRequest, opts ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error) {
	return f(ctx, request, opts...)
}

func TestGRPCSenderBuildsBatch(t *testing.T) {
	calls := 0
	var got *metricsproto.UpdateMetricsRequest
	sender := &GRPCSender{client: grpcMetricsClientFunc(func(_ context.Context, request *metricsproto.UpdateMetricsRequest, _ ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error) {
		calls++
		got = request
		return &metricsproto.UpdateMetricsResponse{}, nil
	})}
	value, delta := 12.5, int64(7)
	batch := []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: &value},
		{ID: "PollCount", MType: models.Counter, Delta: &delta},
		{ID: "ZeroGauge", MType: models.Gauge, Value: new(0.0)},
		{ID: "ZeroCounter", MType: models.Counter, Delta: new(int64(0))},
	}
	if err := sender.SendBatch(batch, 7); err != nil {
		t.Fatal(err)
	}
	value, delta = 99, 99
	want := &metricsproto.UpdateMetricsRequest{Metrics: []*metricsproto.Metric{
		{Id: "Alloc", Type: metricsproto.Metric_GAUGE, Value: 12.5},
		{Id: "PollCount", Type: metricsproto.Metric_COUNTER, Delta: 7},
		{Id: "ZeroGauge", Type: metricsproto.Metric_GAUGE},
		{Id: "ZeroCounter", Type: metricsproto.Metric_COUNTER},
	}}
	if calls != 1 || !proto.Equal(got, want) {
		t.Fatalf("RPC calls = %d, request = %v; want 1, %v", calls, got, want)
	}
}

func TestGRPCSenderSkipsEmptyBatch(t *testing.T) {
	sender := &GRPCSender{client: grpcMetricsClientFunc(func(context.Context, *metricsproto.UpdateMetricsRequest, ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error) {
		t.Fatal("empty batch made an RPC")
		return nil, nil
	})}
	if err := sender.SendBatch(nil, 0); err != nil {
		t.Fatal(err)
	}
}

func TestGRPCSenderRejectsInvalidBatch(t *testing.T) {
	for _, tt := range []struct {
		name   string
		metric models.Metrics
	}{
		{name: "empty ID", metric: models.Metrics{MType: models.Gauge, Value: new(1.0)}},
		{name: "unknown type", metric: models.Metrics{ID: "Bad", MType: "unknown"}},
		{name: "missing value", metric: models.Metrics{ID: "Bad", MType: models.Gauge}},
		{name: "missing delta", metric: models.Metrics{ID: "Bad", MType: models.Counter}},
		{name: "NaN", metric: models.Metrics{ID: "Bad", MType: models.Gauge, Value: new(math.NaN())}},
		{name: "positive infinity", metric: models.Metrics{ID: "Bad", MType: models.Gauge, Value: new(math.Inf(1))}},
		{name: "negative infinity", metric: models.Metrics{ID: "Bad", MType: models.Gauge, Value: new(math.Inf(-1))}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			calls := 0
			sender := &GRPCSender{client: grpcMetricsClientFunc(func(context.Context, *metricsproto.UpdateMetricsRequest, ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error) {
				calls++
				return &metricsproto.UpdateMetricsResponse{}, nil
			})}
			err := sender.SendBatch([]models.Metrics{{ID: "Valid", MType: models.Gauge, Value: new(42.0)}, tt.metric}, 7)
			if status.Code(err) != codes.InvalidArgument || calls != 0 {
				t.Fatalf("error = %v, RPC calls = %d; want InvalidArgument, 0", err, calls)
			}
		})
	}
}

func TestGRPCSenderPreservesStatusWithoutApplicationRetry(t *testing.T) {
	for _, code := range []codes.Code{codes.PermissionDenied, codes.InvalidArgument, codes.Unavailable, codes.Internal, codes.DeadlineExceeded} {
		t.Run(code.String(), func(t *testing.T) {
			calls := 0
			sender := &GRPCSender{client: grpcMetricsClientFunc(func(context.Context, *metricsproto.UpdateMetricsRequest, ...grpc.CallOption) (*metricsproto.UpdateMetricsResponse, error) {
				calls++
				return nil, status.Error(code, "request rejected")
			})}
			err := sender.SendBatch([]models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: new(int64(7))}}, 7)
			if status.Code(err) != code || calls != 1 {
				t.Fatalf("error = %v, RPC calls = %d; want %v, 1", err, calls, code)
			}
		})
	}
}

func TestNewGRPCSenderRequiresAddress(t *testing.T) {
	if sender, err := NewGRPCSender(""); sender != nil || err == nil {
		t.Fatalf("sender = %v, error = %v; want nil, error", sender, err)
	}
}

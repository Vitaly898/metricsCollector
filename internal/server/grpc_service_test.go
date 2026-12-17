package server

import (
	"context"
	"errors"
	"math"
	"net"
	"reflect"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	models "github.com/Vitaly898/metricsCollector/internal/model"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

type grpcBatchStorage struct {
	handler.MetricsStorage
	calls int
	err   error
}

func (s *grpcBatchStorage) UpdateMetrics(metrics []models.Metrics) error {
	s.calls++
	if s.err != nil {
		return s.err
	}
	return s.MetricsStorage.UpdateMetrics(metrics)
}

func TestMetricsServiceUpdateMetrics(t *testing.T) {
	store := &grpcBatchStorage{MetricsStorage: storage.NewMemStorage()}
	if err := store.UpdateGauge("Alloc", 1); err != nil {
		t.Fatal(err)
	}
	if err := store.UpdateCounter("PollCount", 2); err != nil {
		t.Fatal(err)
	}
	svc := NewMetricsService(store, zap.NewNop(), nil)
	request := &metricsproto.UpdateMetricsRequest{Metrics: []*metricsproto.Metric{
		{Id: "Alloc", Type: metricsproto.Metric_GAUGE, Value: 12.5},
		{Id: "PollCount", Type: metricsproto.Metric_COUNTER, Delta: 7},
		{Id: "Alloc", Type: metricsproto.Metric_GAUGE, Value: 13},
		{Id: "PollCount", Type: metricsproto.Metric_COUNTER, Delta: -2},
		{Id: "ZeroGauge"},
		{Id: "ZeroCounter", Type: metricsproto.Metric_COUNTER},
	}}
	for i := 1; i <= 2; i++ {
		response, err := svc.UpdateMetrics(context.Background(), request)
		if err != nil || response == nil {
			t.Fatalf("response = %v, error = %v; want non-nil, nil", response, err)
		}
		if got, want := store.GetAllGauge(), map[string]float64{"Alloc": 13, "ZeroGauge": 0}; !reflect.DeepEqual(got, want) {
			t.Errorf("gauges = %v, want %v", got, want)
		}
		if got, want := store.GetAllCounter(), map[string]int64{"PollCount": 2 + int64(i)*5, "ZeroCounter": 0}; !reflect.DeepEqual(got, want) {
			t.Errorf("counters = %v, want %v", got, want)
		}
		if store.calls != i {
			t.Errorf("batch storage calls = %d, want %d", store.calls, i)
		}
	}
}

func TestMetricsServiceSingleAndEmptyBatches(t *testing.T) {
	for _, metric := range []*metricsproto.Metric{
		nil,
		{Id: "Gauge", Value: 12.5},
		{Id: "Counter", Type: metricsproto.Metric_COUNTER, Delta: 7},
	} {
		name := "empty"
		request := &metricsproto.UpdateMetricsRequest{}
		if metric != nil {
			name = metric.Id
			request.Metrics = []*metricsproto.Metric{metric}
		}
		t.Run(name, func(t *testing.T) {
			store := storage.NewMemStorage()
			response, err := NewMetricsService(store, zap.NewNop(), nil).UpdateMetrics(context.Background(), request)
			if err != nil || response == nil {
				t.Fatalf("response = %v, error = %v; want non-nil, nil", response, err)
			}
			if metric == nil {
				if len(store.GetAllGauge()) != 0 || len(store.GetAllCounter()) != 0 {
					t.Fatal("empty batch changed storage")
				}
			} else if metric.Type == metricsproto.Metric_GAUGE {
				if got, ok := store.GetGauge(metric.Id); !ok || got != metric.Value {
					t.Fatalf("gauge = %v, found = %v; want %v, true", got, ok, metric.Value)
				}
			} else if got, ok := store.GetCounter(metric.Id); !ok || got != metric.Delta {
				t.Fatalf("counter = %d, found = %v; want %d, true", got, ok, metric.Delta)
			}
		})
	}
}

func TestMetricsServiceRejectsEntireInvalidBatch(t *testing.T) {
	for _, tt := range []struct {
		name       string
		metric     *metricsproto.Metric
		nilRequest bool
	}{
		{name: "nil request", nilRequest: true},
		{name: "nil metric"},
		{name: "empty ID", metric: &metricsproto.Metric{Value: 1}},
		{name: "unknown type", metric: &metricsproto.Metric{Id: "Bad", Type: 99}},
		{name: "negative type", metric: &metricsproto.Metric{Id: "Bad", Type: -1}},
		{name: "NaN", metric: &metricsproto.Metric{Id: "Bad", Value: math.NaN()}},
		{name: "positive infinity", metric: &metricsproto.Metric{Id: "Bad", Value: math.Inf(1)}},
		{name: "negative infinity", metric: &metricsproto.Metric{Id: "Bad", Value: math.Inf(-1)}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &grpcBatchStorage{MetricsStorage: storage.NewMemStorage()}
			if err := store.UpdateGauge("Alloc", 1); err != nil {
				t.Fatal(err)
			}
			events := 0
			publisher := audit.NewPublisher(auditObserverFunc(func(context.Context, audit.Event) error { events++; return nil }))
			request := &metricsproto.UpdateMetricsRequest{Metrics: []*metricsproto.Metric{
				{Id: "Alloc", Value: 99}, tt.metric,
			}}
			if tt.nilRequest {
				request = nil
			}
			response, err := NewMetricsService(store, zap.NewNop(), publisher).UpdateMetrics(context.Background(), request)
			if status.Code(err) != codes.InvalidArgument || response != nil {
				t.Fatalf("response = %v, error = %v; want nil, InvalidArgument", response, err)
			}
			if store.calls != 0 || events != 0 {
				t.Fatalf("storage calls = %d, audit events = %d; want 0, 0", store.calls, events)
			}
			if got, _ := store.GetGauge("Alloc"); got != 1 {
				t.Fatalf("invalid batch changed Alloc to %v", got)
			}
		})
	}
}

func TestMetricsServiceStorageError(t *testing.T) {
	store := &grpcBatchStorage{MetricsStorage: storage.NewMemStorage(), err: errors.New("storage unavailable")}
	events := 0
	publisher := audit.NewPublisher(auditObserverFunc(func(context.Context, audit.Event) error { events++; return nil }))
	response, err := NewMetricsService(store, zap.NewNop(), publisher).UpdateMetrics(context.Background(), &metricsproto.UpdateMetricsRequest{
		Metrics: []*metricsproto.Metric{{Id: "Alloc", Value: 12.5}},
	})
	if response != nil || status.Code(err) != codes.Internal {
		t.Fatalf("response = %v, error = %v; want nil, Internal", response, err)
	}
	if store.calls != 1 || events != 0 {
		t.Fatalf("storage calls = %d, audit events = %d; want 1, 0", store.calls, events)
	}
}

func TestMetricsServiceAudit(t *testing.T) {
	for _, tt := range []struct {
		name string
		ip   string
		err  error
	}{
		{name: "IPv4", ip: "192.168.1.42"},
		{name: "IPv6", ip: "2001:db8::1"},
		{name: "failed audit does not undo update", ip: "127.0.0.1", err: errors.New("audit unavailable")},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			var events []audit.Event
			publisher := audit.NewPublisher(auditObserverFunc(func(_ context.Context, event audit.Event) error {
				if got, ok := store.GetGauge("Alloc"); !ok || got != 13 {
					t.Error("audit published before metrics were saved")
				}
				events = append(events, event)
				return tt.err
			}))
			ctx := peer.NewContext(context.Background(), &peer.Peer{Addr: &net.TCPAddr{IP: net.ParseIP(tt.ip), Port: 1234}})
			ctx = metadata.NewIncomingContext(ctx, metadata.Pairs("x-real-ip", "203.0.113.1"))
			before := time.Now().Unix()
			_, err := NewMetricsService(store, zap.NewNop(), publisher).UpdateMetrics(ctx, &metricsproto.UpdateMetricsRequest{
				Metrics: []*metricsproto.Metric{
					{Id: "Alloc", Value: 12.5},
					{Id: "PollCount", Type: metricsproto.Metric_COUNTER, Delta: 7},
					{Id: "Alloc", Value: 13},
				},
			})
			after := time.Now().Unix()
			if err != nil {
				t.Fatal(err)
			}
			if len(events) != 1 {
				t.Fatalf("audit events = %d, want 1", len(events))
			}
			event := events[0]
			if event.IPAddress != tt.ip || !reflect.DeepEqual(event.Metrics, []string{"Alloc", "PollCount", "Alloc"}) {
				t.Errorf("unexpected audit event: %+v", event)
			}
			if event.Timestamp < before || event.Timestamp > after {
				t.Errorf("audit timestamp = %d, want between %d and %d", event.Timestamp, before, after)
			}
		})
	}
}

func TestMetricsServiceCanceledContext(t *testing.T) {
	for _, deadline := range []bool{false, true} {
		name, wantCode := "canceled", codes.Canceled
		ctx, cancel := context.WithCancel(context.Background())
		if deadline {
			cancel()
			name, wantCode = "expired deadline", codes.DeadlineExceeded
			ctx, cancel = context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
		}
		cancel()
		t.Run(name, func(t *testing.T) {
			store := &grpcBatchStorage{MetricsStorage: storage.NewMemStorage()}
			response, err := NewMetricsService(store, zap.NewNop(), nil).UpdateMetrics(ctx, &metricsproto.UpdateMetricsRequest{
				Metrics: []*metricsproto.Metric{{Id: "Alloc", Value: 12.5}},
			})
			if response != nil || status.Code(err) != wantCode || store.calls != 0 {
				t.Fatalf("response = %v, error = %v, calls = %d; want nil, %v, 0", response, err, store.calls, wantCode)
			}
		})
	}
}

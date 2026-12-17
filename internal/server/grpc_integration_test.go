package server

import (
	"context"
	"errors"
	"net"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	"github.com/Vitaly898/metricsCollector/internal/middleware"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func newTestGRPCMetricsClient(t *testing.T, subnet string, store handler.MetricsStorage, publisher handler.AuditPublisher) metricsproto.MetricsClient {
	t.Helper()
	listener := bufconn.Listen(1024 * 1024)
	srv := grpc.NewServer(grpc.UnaryInterceptor(middleware.TrustedSubnetUnaryInterceptor(subnet)))
	metricsproto.RegisterMetricsServer(srv, NewMetricsService(store, zap.NewNop(), publisher))
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = listener.Close()
		if err := <-serveErr; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("gRPC serve error: %v", err)
		}
	})
	conn, err := grpc.NewClient("passthrough:///bufnet",
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) { return listener.DialContext(ctx) }),
	)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return metricsproto.NewMetricsClient(conn)
}

func TestGRPCMetricsServiceWithSubnetInterceptor(t *testing.T) {
	for _, tt := range []struct {
		name        string
		subnet      string
		ips         []string
		invalid     bool
		storageFail bool
		wantCode    codes.Code
	}{
		{name: "trusted IPv4", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42"}, wantCode: codes.OK},
		{name: "untrusted IPv4", subnet: "192.168.1.0/24", ips: []string{"203.0.113.1"}, wantCode: codes.PermissionDenied},
		{name: "missing metadata", subnet: "192.168.1.0/24", wantCode: codes.PermissionDenied},
		{name: "invalid IP", subnet: "192.168.1.0/24", ips: []string{"invalid"}, wantCode: codes.PermissionDenied},
		{name: "multiple IPs", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42", "203.0.113.1"}, wantCode: codes.PermissionDenied},
		{name: "trusted IPv6", subnet: "2001:db8::/32", ips: []string{"2001:db8::1"}, wantCode: codes.OK},
		{name: "untrusted IPv6", subnet: "2001:db8::/32", ips: []string{"2001:db9::1"}, wantCode: codes.PermissionDenied},
		{name: "disabled without metadata", wantCode: codes.OK},
		{name: "disabled with invalid IP", ips: []string{"invalid"}, wantCode: codes.OK},
		{name: "invalid batch", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42"}, invalid: true, wantCode: codes.InvalidArgument},
		{name: "subnet checked before metrics", subnet: "192.168.1.0/24", ips: []string{"203.0.113.1"}, invalid: true, wantCode: codes.PermissionDenied},
		{name: "storage failure", subnet: "192.168.1.0/24", ips: []string{"192.168.1.42"}, storageFail: true, wantCode: codes.Internal},
	} {
		t.Run(tt.name, func(t *testing.T) {
			mem := storage.NewMemStorage()
			var store handler.MetricsStorage = mem
			if tt.storageFail {
				store = failingStorage{MetricsStorage: mem}
			}
			var events atomic.Int32
			publisher := audit.NewPublisher(auditObserverFunc(func(context.Context, audit.Event) error { events.Add(1); return nil }))
			client := newTestGRPCMetricsClient(t, tt.subnet, store, publisher)
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			for _, ip := range tt.ips {
				ctx = metadata.AppendToOutgoingContext(ctx, "x-real-ip", ip)
			}
			request := &metricsproto.UpdateMetricsRequest{Metrics: []*metricsproto.Metric{
				{Id: "Alloc", Value: 12.5},
				{Id: "PollCount", Type: metricsproto.Metric_COUNTER, Delta: 7},
			}}
			if tt.invalid {
				request.Metrics = append(request.Metrics, &metricsproto.Metric{Id: "Bad", Type: 99})
			}
			response, err := client.UpdateMetrics(ctx, request)
			if status.Code(err) != tt.wantCode {
				t.Fatalf("error = %v, want %v", err, tt.wantCode)
			}
			if tt.wantCode == codes.OK {
				if response == nil {
					t.Fatal("successful RPC returned nil response")
				}
				if got, ok := mem.GetGauge("Alloc"); !ok || got != 12.5 {
					t.Errorf("Alloc = %v, found = %v; want 12.5, true", got, ok)
				}
				if got, ok := mem.GetCounter("PollCount"); !ok || got != 7 {
					t.Errorf("PollCount = %d, found = %v; want 7, true", got, ok)
				}
				if got := events.Load(); got != 1 {
					t.Errorf("audit events = %d, want 1", got)
				}
			} else if len(mem.GetAllGauge()) != 0 || len(mem.GetAllCounter()) != 0 || events.Load() != 0 {
				t.Fatal("failed RPC changed storage or published audit")
			}
		})
	}
}

package server

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	"github.com/Vitaly898/metricsCollector/internal/middleware"
	models "github.com/Vitaly898/metricsCollector/internal/model"
	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func newTestTCPGRPCSender(t *testing.T, network, subnet string, store handler.MetricsStorage, extra grpc.UnaryServerInterceptor) (*agent.GRPCSender, *atomic.Int32) {
	t.Helper()
	address := "127.0.0.1:0"
	if network == "tcp6" {
		address = "[::1]:0"
	}
	listener, err := net.Listen(network, address)
	if err != nil {
		if network == "tcp6" {
			t.Skipf("IPv6 loopback unavailable: %v", err)
		}
		t.Fatal(err)
	}
	requests := new(atomic.Int32)
	inspectIP := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
		requests.Add(1)
		md, _ := metadata.FromIncomingContext(ctx)
		ips := md.Get("x-real-ip")
		client, ok := peer.FromContext(ctx)
		if !ok || client.Addr == nil {
			t.Error("RPC has no peer address")
		} else {
			ip, _, err := net.SplitHostPort(client.Addr.String())
			if err != nil || len(ips) != 1 || net.ParseIP(ips[0]) == nil || !net.ParseIP(ips[0]).Equal(net.ParseIP(ip)) {
				t.Errorf("x-real-ip = %v, peer = %v; want one matching IP without port", ips, client.Addr)
			}
		}
		return next(ctx, req)
	}
	interceptors := []grpc.UnaryServerInterceptor{inspectIP, middleware.TrustedSubnetUnaryInterceptor(subnet)}
	if extra != nil {
		interceptors = append(interceptors, extra)
	}
	srv := grpc.NewServer(grpc.ChainUnaryInterceptor(interceptors...))
	metricsproto.RegisterMetricsServer(srv, NewMetricsService(store, zap.NewNop(), nil))
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(listener) }()
	t.Cleanup(func() {
		srv.Stop()
		_ = listener.Close()
		if err := <-serveErr; err != nil && !errors.Is(err, grpc.ErrServerStopped) {
			t.Errorf("gRPC serve error: %v", err)
		}
	})
	sender, err := agent.NewGRPCSender(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sender.Close() })
	return sender, requests
}

func TestGRPCSenderTCPMetadataAndBatches(t *testing.T) {
	for _, network := range []string{"tcp4", "tcp6"} {
		for _, access := range []struct {
			name   string
			subnet string
			denied bool
		}{
			{name: "trusted", subnet: "127.0.0.0/8"},
			{name: "untrusted", subnet: "192.0.2.0/24", denied: true},
			{name: "disabled"},
		} {
			t.Run(network+"/"+access.name, func(t *testing.T) {
				subnet := access.subnet
				if network == "tcp6" && access.name == "trusted" {
					subnet = "::1/128"
				}
				store := storage.NewMemStorage()
				sender, requests := newTestTCPGRPCSender(t, network, subnet, store, nil)
				batch := []models.Metrics{
					{ID: "Alloc", MType: models.Gauge, Value: new(12.5)},
					{ID: "PollCount", MType: models.Counter, Delta: new(int64(7))},
				}
				err := sender.SendBatch(batch, 7)
				if access.denied {
					if status.Code(err) != codes.PermissionDenied || requests.Load() != 1 {
						t.Fatalf("error = %v, requests = %d; want PermissionDenied, 1", err, requests.Load())
					}
					if len(store.GetAllGauge()) != 0 || len(store.GetAllCounter()) != 0 {
						t.Fatal("denied batch changed storage")
					}
					return
				}
				if err != nil {
					t.Fatal(err)
				}
				if got, ok := store.GetGauge("Alloc"); !ok || got != 12.5 {
					t.Fatalf("Alloc = %v, found = %v; want 12.5, true", got, ok)
				}
				batch = []models.Metrics{
					{ID: "Alloc", MType: models.Gauge, Value: new(0.0)},
					{ID: "PollCount", MType: models.Counter, Delta: new(int64(3))},
				}
				if err := sender.SendBatch(batch, 10); err != nil {
					t.Fatal(err)
				}
				if got, ok := store.GetGauge("Alloc"); !ok || got != 0 {
					t.Fatalf("Alloc = %v, found = %v; want 0, true", got, ok)
				}
				const parallel = 8
				batch = []models.Metrics{
					{ID: "Alloc", MType: models.Gauge, Value: new(42.0)},
					{ID: "PollCount", MType: models.Counter, Delta: new(int64(1))},
				}
				var workers sync.WaitGroup
				errs := make(chan error, parallel)
				for range parallel {
					workers.Go(func() { errs <- sender.SendBatch(batch, 18) })
				}
				workers.Wait()
				close(errs)
				for err := range errs {
					if err != nil {
						t.Fatal(err)
					}
				}
				if got, _ := store.GetCounter("PollCount"); got != 10+parallel {
					t.Errorf("PollCount = %d, want %d", got, 10+parallel)
				}
				if got, _ := store.GetGauge("Alloc"); got != 42 {
					t.Errorf("Alloc = %v, want 42", got)
				}
				if got := requests.Load(); got != 2+parallel {
					t.Errorf("requests = %d, want %d", got, 2+parallel)
				}
			})
		}
	}
}

type grpcAgentCollector struct {
	polls atomic.Int64
	first chan struct{}
	once  sync.Once
}

func (c *grpcAgentCollector) Collect() map[string]float64 {
	n := c.polls.Add(1)
	c.once.Do(func() { close(c.first) })
	return map[string]float64{"Alloc": float64(n)}
}

func (*grpcAgentCollector) CollectSystem() map[string]float64 { return nil }

func waitGRPCSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for gRPC test synchronization")
	}
}

func TestGRPCAgentFinalBatchAfterCancellation(t *testing.T) {
	store := storage.NewMemStorage()
	sender, requests := newTestTCPGRPCSender(t, "tcp4", "127.0.0.0/8", store, nil)
	collector := &grpcAgentCollector{first: make(chan struct{})}
	a := agent.NewAgent(collector, sender, time.Millisecond, time.Hour, 2)
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	var runErr error
	go func() { runErr = a.Run(ctx); close(finished) }()
	t.Cleanup(func() { cancel(); waitGRPCSignal(t, finished) })
	waitGRPCSignal(t, collector.first)
	cancel()
	waitGRPCSignal(t, finished)
	if runErr != nil {
		t.Fatal(runErr)
	}
	if got, want := store.GetAllCounter()["PollCount"], collector.polls.Load(); got != want || got == 0 {
		t.Errorf("delivered PollCount = %d, collected = %d", got, want)
	}
	if got, want := store.GetAllGauge()["Alloc"], float64(collector.polls.Load()); got != want {
		t.Errorf("final Alloc = %v, want %v", got, want)
	}
	if got := requests.Load(); got != 1 {
		t.Errorf("requests = %d, want one final batch", got)
	}
}

func TestGRPCAgentConcurrentShutdownAndRecovery(t *testing.T) {
	for _, firstCode := range []codes.Code{codes.OK, codes.PermissionDenied, codes.Unavailable} {
		t.Run(firstCode.String(), func(t *testing.T) {
			entered, second, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
			unblock := sync.OnceFunc(func() { close(release) })
			var calls atomic.Int32
			extra := func(ctx context.Context, req any, _ *grpc.UnaryServerInfo, next grpc.UnaryHandler) (any, error) {
				if calls.Load() == 0 {
					positive := false
					for _, metric := range req.(*metricsproto.UpdateMetricsRequest).Metrics {
						if metric.Id == "PollCount" && metric.Type == metricsproto.Metric_COUNTER && metric.Delta > 0 {
							positive = true
						}
					}
					if !positive {
						return next(ctx, req)
					}
				}
				switch calls.Add(1) {
				case 1:
					close(entered)
					<-release
					if firstCode != codes.OK {
						return nil, status.Error(firstCode, "first batch rejected")
					}
				case 2:
					response, err := next(ctx, req)
					close(second)
					return response, err
				}
				return next(ctx, req)
			}
			store := storage.NewMemStorage()
			sender, _ := newTestTCPGRPCSender(t, "tcp4", "127.0.0.0/8", store, extra)
			collector := &grpcAgentCollector{first: make(chan struct{})}
			a := agent.NewAgent(collector, sender, time.Millisecond, 5*time.Millisecond, 2)
			ctx, cancel := context.WithCancel(context.Background())
			finished := make(chan struct{})
			var runErr error
			go func() { runErr = a.Run(ctx); close(finished) }()
			t.Cleanup(func() { cancel(); unblock(); waitGRPCSignal(t, finished) })
			waitGRPCSignal(t, entered)
			waitGRPCSignal(t, second)
			cancel()
			select {
			case <-finished:
				t.Fatal("agent stopped while a gRPC batch was active")
			default:
			}
			unblock()
			waitGRPCSignal(t, finished)
			if runErr != nil {
				t.Fatal(runErr)
			}
			if got, want := store.GetAllCounter()["PollCount"], collector.polls.Load(); got != want || got == 0 {
				t.Errorf("delivered PollCount = %d, collected = %d", got, want)
			}
			if got, want := store.GetAllGauge()["Alloc"], float64(collector.polls.Load()); got != want {
				t.Errorf("final Alloc = %v, want %v", got, want)
			}
			if calls.Load() < 3 {
				t.Errorf("RPC calls = %d, want concurrent batches and a final batch", calls.Load())
			}
		})
	}
}

func TestGRPCSenderClosedConnection(t *testing.T) {
	store := storage.NewMemStorage()
	sender, requests := newTestTCPGRPCSender(t, "tcp4", "", store, nil)
	if err := sender.Close(); err != nil {
		t.Fatal(err)
	}
	err := sender.SendBatch([]models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: new(12.5)}}, 0)
	if err == nil || requests.Load() != 0 || len(store.GetAllGauge()) != 0 {
		t.Fatalf("error = %v, requests = %d; want error, 0", err, requests.Load())
	}
}

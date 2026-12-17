package main

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"

	metricsproto "github.com/Vitaly898/metricsCollector/internal/proto"
)

type agentRPCService struct {
	metricsproto.UnimplementedMetricsServer
	handle func(context.Context, *metricsproto.UpdateMetricsRequest) (*metricsproto.UpdateMetricsResponse, error)
}

func (s agentRPCService) UpdateMetrics(ctx context.Context, req *metricsproto.UpdateMetricsRequest) (*metricsproto.UpdateMetricsResponse, error) {
	return s.handle(ctx, req)
}

type agentConnectionStats struct {
	closed chan struct{}
	once   sync.Once
}

func (*agentConnectionStats) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context {
	return ctx
}
func (*agentConnectionStats) HandleRPC(context.Context, stats.RPCStats) {}
func (*agentConnectionStats) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context {
	return ctx
}
func (s *agentConnectionStats) HandleConn(_ context.Context, event stats.ConnStats) {
	if _, ok := event.(*stats.ConnEnd); ok {
		s.once.Do(func() { close(s.closed) })
	}
}

func waitAgentSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for agent")
	}
}

func TestRunAgentSelectsGRPCAndClosesConnectionAfterFinalBatch(t *testing.T) {
	for _, code := range []codes.Code{codes.OK, codes.PermissionDenied} {
		t.Run(code.String(), func(t *testing.T) {
			var httpRequests, rpcRequests atomic.Int32
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				httpRequests.Add(1)
				w.WriteHeader(http.StatusOK)
			}))
			defer httpServer.Close()
			listener, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			connection := &agentConnectionStats{closed: make(chan struct{})}
			srv := grpc.NewServer(grpc.StatsHandler(connection))
			ready := make(chan struct{})
			var once sync.Once
			metricsproto.RegisterMetricsServer(srv, agentRPCService{handle: func(ctx context.Context, req *metricsproto.UpdateMetricsRequest) (*metricsproto.UpdateMetricsResponse, error) {
				rpcRequests.Add(1)
				md, _ := metadata.FromIncomingContext(ctx)
				if ips := md.Get("x-real-ip"); len(ips) != 1 || ips[0] != "127.0.0.1" {
					t.Errorf("x-real-ip = %v, want 127.0.0.1", ips)
				}
				for _, metric := range req.Metrics {
					if metric.Id == "PollCount" && metric.Type == metricsproto.Metric_COUNTER && metric.Delta > 0 {
						once.Do(func() { close(ready) })
					}
				}
				if code != codes.OK {
					return nil, status.Error(code, "batch rejected")
				}
				return &metricsproto.UpdateMetricsResponse{}, nil
			}})
			go func() { _ = srv.Serve(listener) }()
			defer srv.Stop()
			ctx, cancel := context.WithCancel(context.Background())
			finished := make(chan struct{})
			var runErr error
			go func() {
				runErr = runAgent(ctx, agentConfig{
					addr: strings.TrimPrefix(httpServer.URL, "http://"), grpcAddr: listener.Addr().String(),
					pollInterval: time.Millisecond, reportInterval: 5 * time.Millisecond, rateLimit: 2,
					cryptoKey: filepath.Join(t.TempDir(), "HTTP-only-key.pem"),
				})
				close(finished)
			}()
			t.Cleanup(func() { cancel(); waitAgentSignal(t, finished) })
			waitAgentSignal(t, ready)
			cancel()
			waitAgentSignal(t, finished)
			if status.Code(runErr) != code {
				t.Fatalf("runAgent error = %v, want %v", runErr, code)
			}
			if httpRequests.Load() != 0 || rpcRequests.Load() < 2 {
				t.Fatalf("HTTP requests = %d, RPC requests = %d; want 0 and periodic/final RPCs", httpRequests.Load(), rpcRequests.Load())
			}
			waitAgentSignal(t, connection.closed)
		})
	}
}

func TestRunAgentUsesHTTPWhenGRPCAddressIsEmpty(t *testing.T) {
	ready := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		once.Do(func() { close(ready) })
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	finished := make(chan struct{})
	var runErr error
	go func() {
		runErr = runAgent(ctx, agentConfig{
			addr: strings.TrimPrefix(srv.URL, "http://"), pollInterval: time.Millisecond,
			reportInterval: 5 * time.Millisecond, rateLimit: 1,
		})
		close(finished)
	}()
	t.Cleanup(func() { cancel(); waitAgentSignal(t, finished) })
	waitAgentSignal(t, ready)
	cancel()
	waitAgentSignal(t, finished)
	if runErr != nil {
		t.Fatal(runErr)
	}
}

func TestRunAgentHTTPReturnsKeyError(t *testing.T) {
	err := runAgent(context.Background(), agentConfig{cryptoKey: filepath.Join(t.TempDir(), "missing.pem")})
	if err == nil || !strings.Contains(err.Error(), "load public key") {
		t.Fatalf("error = %v, want public key loading error", err)
	}
}

package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync"
	"testing"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/config"
	models "github.com/Vitaly898/metricsCollector/internal/model"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func startTestGRPCServer(t *testing.T, srv *GRPCServer) {
	t.Helper()
	result := make(chan error, 1)
	go func() { result <- srv.Run() }()
	t.Cleanup(func() {
		if err := srv.Stop(context.Background()); err != nil {
			t.Error(err)
		}
		select {
		case err := <-result:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("gRPC Run did not return after Stop")
		}
	})
}

func TestGRPCServerSharesStorageWithHTTP(t *testing.T) {
	for _, allowed := range []bool{false, true} {
		t.Run(strconv.FormatBool(allowed), func(t *testing.T) {
			cfg := config.Config{GRPCAddr: "127.0.0.1:0", TrustedSubnet: "192.0.2.0/24"}
			if allowed {
				cfg.TrustedSubnet = "127.0.0.0/8"
			}
			store := storage.NewMemStorage()
			if err := store.UpdateCounter("PollCount", 2); err != nil {
				t.Fatal(err)
			}
			srv, err := NewGRPC(cfg, store, zap.NewNop(), nil)
			if err != nil {
				t.Fatal(err)
			}
			startTestGRPCServer(t, srv)
			sender, err := agent.NewGRPCSender(srv.listener.Addr().String())
			if err != nil {
				t.Fatal(err)
			}
			defer sender.Close()
			err = sender.SendBatch([]models.Metrics{
				{ID: "Alloc", MType: models.Gauge, Value: new(12.5)},
				{ID: "PollCount", MType: models.Counter, Delta: new(int64(7))},
			}, 7)
			wantCounter := "2"
			if allowed {
				if err != nil {
					t.Fatal(err)
				}
				wantCounter = "9"
			} else if status.Code(err) != codes.PermissionDenied {
				t.Fatalf("error = %v, want PermissionDenied", err)
			}
			httpServer := New(cfg, store, zap.NewNop(), nil, nil)
			rec := httptest.NewRecorder()
			httpServer.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/value/counter/PollCount", nil))
			if rec.Code != http.StatusOK || rec.Body.String() != wantCounter {
				t.Fatalf("HTTP read: status = %d, body = %q; want 200, %q", rec.Code, rec.Body.String(), wantCounter)
			}
		})
	}
}

type grpcCloseListener struct {
	net.Listener
	closed chan struct{}
	once   sync.Once
}

func (l *grpcCloseListener) Close() error {
	err := l.Listener.Close()
	l.once.Do(func() { close(l.closed) })
	return err
}

func TestGRPCServerStopWaitsForActiveAudit(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	publisher := audit.NewPublisher(auditObserverFunc(func(context.Context, audit.Event) error {
		close(entered)
		<-release
		return nil
	}))
	srv, err := NewGRPC(config.Config{GRPCAddr: "127.0.0.1:0"}, storage.NewMemStorage(), zap.NewNop(), publisher)
	if err != nil {
		t.Fatal(err)
	}
	listener := &grpcCloseListener{Listener: srv.listener, closed: make(chan struct{})}
	srv.listener = listener
	startTestGRPCServer(t, srv)
	t.Cleanup(unblock)
	sender, err := agent.NewGRPCSender(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	sent := make(chan error, 1)
	go func() {
		sent <- sender.SendBatch([]models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: new(12.5)}}, 0)
	}()
	waitGRPCSignal(t, entered)
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Stop(context.Background()) }()
	waitGRPCSignal(t, listener.closed)
	select {
	case err := <-stopped:
		t.Fatalf("Stop returned before audit completed: %v", err)
	default:
	}
	unblock()
	select {
	case err := <-sent:
		if err != nil {
			t.Fatalf("shutdown interrupted active RPC: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("active RPC did not complete")
	}
	select {
	case err := <-stopped:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Stop did not return after audit completed")
	}
}

func TestGRPCServerStopBeforeRunClosesListener(t *testing.T) {
	srv, err := NewGRPC(config.Config{GRPCAddr: "127.0.0.1:0"}, storage.NewMemStorage(), zap.NewNop(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Stop(context.Background())
	if err := srv.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := srv.Run(); err != nil {
		t.Fatal(err)
	}
	if conn, err := srv.listener.Accept(); !errors.Is(err, net.ErrClosed) {
		if conn != nil {
			_ = conn.Close()
		}
		t.Fatalf("listener error = %v, want net.ErrClosed", err)
	}
}

func TestNewGRPCRejectsUnavailableAddress(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	for _, address := range []string{"", "missing-port", busy.Addr().String()} {
		t.Run(address, func(t *testing.T) {
			srv, err := NewGRPC(config.Config{GRPCAddr: address}, storage.NewMemStorage(), zap.NewNop(), nil)
			if err == nil {
				_ = srv.Stop(context.Background())
				t.Fatal("invalid address returned no error")
			}
		})
	}
}

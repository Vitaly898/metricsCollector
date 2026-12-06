package main

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/Vitaly898/metricsCollector/internal/config"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

type serverFuncs struct {
	run  func() error
	stop func(context.Context) error
}

func (s serverFuncs) Run() error { return s.run() }

func (s serverFuncs) Stop(ctx context.Context) error { return s.stop(ctx) }

func TestServeWaitsForHandlersAfterCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	closed := make(chan struct{})
	stopping := make(chan context.Context, 1)
	release := make(chan struct{})
	defer close(release)
	srv := serverFuncs{
		run: func() error {
			<-closed
			return http.ErrServerClosed
		},
		stop: func(ctx context.Context) error {
			close(closed)
			stopping <- ctx
			<-release
			return nil
		},
	}
	result := make(chan error, 1)
	go func() { result <- serve(ctx, srv) }()
	cancel()
	select {
	case shutdownCtx := <-stopping:
		if shutdownCtx.Err() != nil {
			t.Fatalf("shutdown context canceled: %v", shutdownCtx.Err())
		}
		if deadline, ok := shutdownCtx.Deadline(); ok {
			t.Fatalf("shutdown would interrupt active handlers at %v", deadline)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop accepting requests")
	}
	select {
	case err := <-result:
		t.Fatalf("returned before active handlers completed: %v", err)
	default:
	}
	release <- struct{}{}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not finish shutdown")
	}
}

func TestServeReturnsRunAndStopErrors(t *testing.T) {
	runErr := errors.New("listen failed")
	stopErr := errors.New("shutdown failed")
	stopped := false
	srv := serverFuncs{
		run: func() error { return runErr },
		stop: func(context.Context) error {
			stopped = true
			return stopErr
		},
	}
	err := serve(context.Background(), srv)
	if !stopped || !errors.Is(err, runErr) || !errors.Is(err, stopErr) {
		t.Fatalf("stopped = %v, error = %v, want both errors", stopped, err)
	}
}

func TestRunServerReturnsFinalSaveError(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := runServer(ctx, config.Config{
		Addr: "127.0.0.1:0", FileStoragePath: filepath.Join(t.TempDir(), "missing", "metrics.json"),
		StoreInterval: time.Hour,
	}, zap.NewNop())
	if err == nil || !strings.Contains(err.Error(), "save final metrics") {
		t.Fatalf("runServer error = %v, want final save error", err)
	}
}

func TestRunServerFlushesRestoredMetrics(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.json")
	initial := storage.NewFileStorage(storage.NewMemStorage(), path, 0, false)
	if err := initial.UpdateCounter("PollCount", 21); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := runServer(ctx, config.Config{
		Addr: "127.0.0.1:0", FileStoragePath: path, StoreInterval: -time.Second, Restore: true,
	}, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
	loaded := storage.NewFileStorage(storage.NewMemStorage(), path, 0, false)
	if err := loaded.Load(); err != nil {
		t.Fatal(err)
	}
	if count, ok := loaded.GetCounter("PollCount"); !ok || count != 21 {
		t.Fatalf("stored PollCount = %d, exists %v, want 21", count, ok)
	}
}

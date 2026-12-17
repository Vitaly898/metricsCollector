package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"

	"github.com/Vitaly898/metricsCollector/internal/config"
)

func waitServerSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server shutdown")
	}
}

func TestServeStopsEveryTransportBeforeWaiting(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	firstClosed, secondClosed := make(chan struct{}), make(chan struct{})
	firstStopping, secondStopping := make(chan struct{}), make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	first := serverFuncs{
		run: func() error { <-firstClosed; return http.ErrServerClosed },
		stop: func(context.Context) error {
			close(firstClosed)
			close(firstStopping)
			<-release
			return nil
		},
	}
	second := serverFuncs{
		run: func() error { <-secondClosed; return nil },
		stop: func(context.Context) error {
			close(secondClosed)
			close(secondStopping)
			return nil
		},
	}
	result := make(chan error, 1)
	go func() { result <- serve(ctx, first, second) }()
	cancel()
	waitServerSignal(t, firstStopping)
	waitServerSignal(t, secondStopping)
	select {
	case err := <-result:
		t.Fatalf("returned before the active transport drained: %v", err)
	default:
	}
	release <- struct{}{}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("transports did not finish shutdown")
	}
}

func TestServeFailureStopsEveryTransportAndJoinsErrors(t *testing.T) {
	runErr := errors.New("HTTP bind failed")
	firstStopErr, secondStopErr := errors.New("first stop failed"), errors.New("second stop failed")
	secondClosed := make(chan struct{})
	var stopped [2]bool
	first := serverFuncs{
		run:  func() error { return runErr },
		stop: func(context.Context) error { stopped[0] = true; return firstStopErr },
	}
	second := serverFuncs{
		run: func() error { <-secondClosed; return nil },
		stop: func(context.Context) error {
			stopped[1] = true
			close(secondClosed)
			return secondStopErr
		},
	}
	err := serve(context.Background(), first, second)
	if !stopped[0] || !stopped[1] || !errors.Is(err, runErr) || !errors.Is(err, firstStopErr) || !errors.Is(err, secondStopErr) {
		t.Fatalf("stopped = %v, error = %v; want both transports and all errors", stopped, err)
	}
}

func TestRunServerGRPCBindFailureStillSavesFinalMetrics(t *testing.T) {
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	err = runServer(context.Background(), config.Config{
		Addr: "127.0.0.1:0", GRPCAddr: busy.Addr().String(),
		FileStoragePath: filepath.Join(t.TempDir(), "missing", "metrics.json"), StoreInterval: time.Hour,
	}, zap.NewNop())
	if err == nil || !strings.Contains(err.Error(), "init gRPC server") || !strings.Contains(err.Error(), "save final metrics") {
		t.Fatalf("error = %v, want gRPC initialization and final save errors", err)
	}
}

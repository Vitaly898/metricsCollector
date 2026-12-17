package main

import (
	"context"
	"crypto/rsa"
	"database/sql"
	"errors"
	"flag"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/config"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
	"github.com/Vitaly898/metricsCollector/internal/handler"
	"github.com/Vitaly898/metricsCollector/internal/repository"
	"github.com/Vitaly898/metricsCollector/internal/server"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		log.Fatal(err)
	}
}

// run returns after all deferred cleanup, before main reports a fatal error.
func run(args []string) error {
	zapLogger, err := zap.NewProduction()
	if err != nil {
		return fmt.Errorf("init logger: %w", err)
	}
	defer func() { _ = zapLogger.Sync() }()

	cfg, err := config.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("parse server configuration: %w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGQUIT)
	defer stop()
	return runServer(ctx, cfg, zapLogger)
}

func runServer(ctx context.Context, cfg config.Config, zapLogger *zap.Logger) (err error) {
	var privateKey *rsa.PrivateKey
	if cfg.CryptoKey != "" {
		privateKey, err = cryptoutil.LoadPrivateKey(cfg.CryptoKey)
		if err != nil {
			return fmt.Errorf("load private key: %w", err)
		}
	}

	var observers []audit.Observer
	if cfg.AuditURL != "" {
		observer, err := audit.NewHTTPObserver(cfg.AuditURL)
		if err != nil {
			return fmt.Errorf("init HTTP audit: %w", err)
		}
		observers = append(observers, observer)
	}
	if cfg.AuditFile != "" {
		observer, err := audit.NewFileObserver(cfg.AuditFile)
		if err != nil {
			return fmt.Errorf("init file audit: %w", err)
		}
		defer func() {
			if closeErr := observer.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close audit file: %w", closeErr))
			}
		}()
		observers = append(observers, observer)
	}
	var publisher handler.AuditPublisher
	if len(observers) > 0 {
		publisher = audit.NewPublisher(observers...)
	}

	var (
		db    *sql.DB
		store handler.MetricsStorage
	)

	if cfg.DatabaseDSN != "" {
		db, err = sql.Open("pgx", cfg.DatabaseDSN)
		if err != nil {
			return fmt.Errorf("open database: %w", err)
		}
		defer func() {
			if closeErr := db.Close(); closeErr != nil {
				err = errors.Join(err, fmt.Errorf("close database: %w", closeErr))
			}
		}()

		store, err = repository.NewPostgresStorage(db)
		if err != nil {
			return fmt.Errorf("init database storage: %w", err)
		}
	} else {
		memStorage := storage.NewMemStorage()
		fileStorage := storage.NewFileStorage(memStorage, cfg.FileStoragePath, cfg.StoreInterval, cfg.Restore)
		fileStorage.Start()
		defer func() {
			if saveErr := fileStorage.Stop(); saveErr != nil {
				err = errors.Join(err, fmt.Errorf("save final metrics: %w", saveErr))
			}
		}()

		store = fileStorage
	}

	srv := server.New(cfg, store, zapLogger, publisher, privateKey)
	servers := []applicationServer{srv}
	if cfg.GRPCAddr != "" {
		grpcServer, err := server.NewGRPC(cfg, store, zapLogger, publisher)
		if err != nil {
			return fmt.Errorf("init gRPC server: %w", err)
		}
		servers = append(servers, grpcServer)
	}
	return serve(ctx, servers...)
}

type applicationServer interface {
	Run() error
	Stop(context.Context) error
}

// serve starts all transports and stops them together on cancellation or a serve error.
// Shutdown begins concurrently, then waits for every handler and audit notification.
// Storage and audit resources remain open until all transports have stopped.
func serve(ctx context.Context, servers ...applicationServer) error {
	if len(servers) == 0 {
		return nil
	}
	runErr := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { runErr <- srv.Run() }()
	}
	var errs []error
	finished := 0
	select {
	case <-ctx.Done():
	case err := <-runErr:
		finished++
		if !errors.Is(err, http.ErrServerClosed) {
			errs = append(errs, err)
		}
	}
	stopErr := make(chan error, len(servers))
	for _, srv := range servers {
		go func() { stopErr <- srv.Stop(context.Background()) }()
	}
	for range servers {
		errs = append(errs, <-stopErr)
	}
	for finished < len(servers) {
		if err := <-runErr; !errors.Is(err, http.ErrServerClosed) {
			errs = append(errs, err)
		}
		finished++
	}
	return errors.Join(errs...)
}

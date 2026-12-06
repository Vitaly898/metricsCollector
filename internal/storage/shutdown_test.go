package storage

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func assertStoredCounter(t *testing.T, path string, want int64) {
	t.Helper()
	mem := NewMemStorage()
	loaded := NewFileStorage(mem, path, time.Hour, false)
	if err := loaded.Load(); err != nil {
		t.Fatal(err)
	}
	if got, ok := mem.GetCounter("PollCount"); !ok || got != want {
		t.Fatalf("stored PollCount = %d, exists %v, want %d", got, ok, want)
	}
}

func TestFileStorageStopSavesAtEveryInterval(t *testing.T) {
	for _, interval := range []time.Duration{time.Hour, 0, -time.Second} {
		for _, start := range []bool{false, true} {
			name := interval.String() + "/withoutStart"
			if start {
				name = interval.String() + "/withStart"
			}
			t.Run(name, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "metrics.json")
				mem := NewMemStorage()
				fs := NewFileStorage(mem, path, interval, false)
				if start {
					fs.Start()
				}
				if err := mem.UpdateCounter("PollCount", 42); err != nil {
					t.Fatal(err)
				}
				if _, err := os.Stat(path); !os.IsNotExist(err) {
					t.Fatalf("expected unsaved metrics, stat error: %v", err)
				}
				if err := fs.Stop(); err != nil {
					t.Fatal(err)
				}
				assertStoredCounter(t, path, 42)
			})
		}
	}
}

func TestFileStorageStopReturnsSaveError(t *testing.T) {
	fs := NewFileStorage(NewMemStorage(), filepath.Join(t.TempDir(), "missing", "metrics.json"), time.Hour, false)
	fs.Start()
	err := fs.Stop()
	var pathErr *os.PathError
	if !errors.As(err, &pathErr) {
		t.Fatalf("Stop error = %v, want filesystem error", err)
	}
	if repeated := fs.Stop(); !errors.Is(repeated, err) {
		t.Fatalf("repeated Stop error = %v, want %v", repeated, err)
	}
}

func TestFileStorageConcurrentSaves(t *testing.T) {
	const workers, updates = 12, 12
	path := filepath.Join(t.TempDir(), "metrics.json")
	fs := NewFileStorage(NewMemStorage(), path, 0, false)
	start := make(chan struct{})
	errs := make(chan error, workers)
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			<-start
			for range updates {
				if err := fs.UpdateCounter("PollCount", 1); err != nil {
					errs <- err
					return
				}
				if err := fs.Save(); err != nil {
					errs <- err
					return
				}
			}
		})
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("concurrent save: %v", err)
	}
	assertStoredCounter(t, path, workers*updates)
}

func TestFileStorageConcurrentStartAndStop(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metrics.json")
	mem := NewMemStorage()
	if err := mem.UpdateCounter("PollCount", 7); err != nil {
		t.Fatal(err)
	}
	fs := NewFileStorage(mem, path, time.Millisecond, false)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			fs.Start()
			if err := fs.Stop(); err != nil {
				t.Errorf("Stop: %v", err)
			}
		})
	}
	wg.Wait()
	assertStoredCounter(t, path, 7)
}

package agent

import (
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	models "github.com/Vitaly898/metricsCollector/internal/model"
)

type collectorFuncs struct {
	collect       func() map[string]float64
	collectSystem func() map[string]float64
}

func (c collectorFuncs) Collect() map[string]float64 {
	if c.collect != nil {
		return c.collect()
	}
	return nil
}

func (c collectorFuncs) CollectSystem() map[string]float64 {
	if c.collectSystem != nil {
		return c.collectSystem()
	}
	return nil
}

type shutdownTransport struct {
	mu      sync.Mutex
	batches [][]models.Metrics
	handle  func(int) (int, error)
}

func (rt *shutdownTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	defer req.Body.Close()
	reader, err := gzip.NewReader(req.Body)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	var metrics []models.Metrics
	if err := json.NewDecoder(reader).Decode(&metrics); err != nil {
		return nil, err
	}
	rt.mu.Lock()
	rt.batches = append(rt.batches, metrics)
	attempt := len(rt.batches)
	rt.mu.Unlock()
	status := http.StatusOK
	if rt.handle != nil {
		status, err = rt.handle(attempt)
		if err != nil {
			return nil, err
		}
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header)}, nil
}

func (rt *shutdownTransport) snapshot() [][]models.Metrics {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return append([][]models.Metrics(nil), rt.batches...)
}

func waitShutdownSignal(t *testing.T, signal <-chan struct{}) {
	t.Helper()
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for shutdown test synchronization")
	}
}

func waitShutdownCondition(t *testing.T, condition func() bool) {
	t.Helper()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	deadline := time.After(5 * time.Second)
	for !condition() {
		select {
		case <-ticker.C:
		case <-deadline:
			t.Fatal("timed out waiting for shutdown test condition")
		}
	}
}

func startShutdownAgent(t *testing.T, a *Agent, release func()) context.CancelFunc {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	go a.Run(ctx)
	t.Cleanup(func() {
		cancel()
		if release != nil {
			release()
		}
		select {
		case <-a.done:
		case <-time.After(5 * time.Second):
			t.Error("agent did not stop during test cleanup")
		}
	})
	return cancel
}

func newShutdownSender(transport http.RoundTripper) *Sender {
	sender := NewSender("http://localhost:8080", "", nil)
	sender.client.Transport = transport
	return sender
}

func newCountingAgent(transport http.RoundTripper, rateLimit int) *Agent {
	var sequence atomic.Int64
	sequence.Store(1)
	collector := collectorFuncs{collect: func() map[string]float64 {
		return map[string]float64{"Alloc": float64(sequence.Add(1))}
	}}
	a := NewAgent(collector, newShutdownSender(transport), time.Millisecond, 3*time.Millisecond, rateLimit)
	a.storage.UpdateGauges(map[string]float64{"Alloc": 1})
	a.storage.AddPollCount()
	return a
}

func waitShutdownCollectors(t *testing.T, a *Agent) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		a.collectors.Wait()
		close(done)
	}()
	waitShutdownSignal(t, done)
}

func assertFinalShutdownBatch(t *testing.T, a *Agent, batches [][]models.Metrics, wantGauge float64, wantPollCount int64) {
	t.Helper()
	if a.err != nil {
		t.Fatal(a.err)
	}
	if len(batches) == 0 {
		t.Fatal("no batches were sent")
	}
	var total int64
	for _, batch := range batches {
		counter, ok := findMetric(batch, "PollCount", models.Counter)
		if !ok || counter.Delta == nil || *counter.Delta < 0 {
			t.Fatalf("invalid PollCount: %+v", counter)
		}
		total += *counter.Delta
	}
	if total != wantPollCount {
		t.Fatalf("delivered PollCount = %d, want %d", total, wantPollCount)
	}
	gauge, ok := findMetric(batches[len(batches)-1], "Alloc", models.Gauge)
	if !ok || gauge.Value == nil || *gauge.Value != wantGauge {
		t.Fatalf("final Alloc = %+v, want %v", gauge, wantGauge)
	}
	if got := a.sender.(*Sender).lastPollCount; got != wantPollCount {
		t.Errorf("confirmed PollCount = %d, want %d", got, wantPollCount)
	}
}

func TestAgentShutdownWaitsForCollectionAndFlushesBeforeFirstReport(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	collector := collectorFuncs{collect: func() map[string]float64 {
		close(entered)
		<-release
		return map[string]float64{"Alloc": 42}
	}}
	transport := &shutdownTransport{}
	a := NewAgent(collector, newShutdownSender(transport), time.Millisecond, time.Hour, 1)
	cancel := startShutdownAgent(t, a, unblock)
	waitShutdownSignal(t, entered)
	cancel()
	select {
	case <-a.done:
		t.Fatal("agent stopped before the active collection finished")
	default:
	}
	unblock()
	waitShutdownSignal(t, a.done)
	batches := transport.snapshot()
	if len(batches) != 1 {
		t.Fatalf("sent %d batches before the first report tick, want one final batch", len(batches))
	}
	assertFinalShutdownBatch(t, a, batches, 42, 1)
}

func TestAgentShutdownDrainsActiveAndQueuedBatches(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	transport := &shutdownTransport{handle: func(attempt int) (int, error) {
		if attempt == 1 {
			close(entered)
			<-release
		}
		return http.StatusOK, nil
	}}
	a := newCountingAgent(transport, 1)
	cancel := startShutdownAgent(t, a, unblock)
	waitShutdownSignal(t, entered)
	waitShutdownCondition(t, func() bool { return len(a.jobs) == 1 })
	cancel()
	waitShutdownCollectors(t, a)
	gauges, pollCount := a.storage.Snapshot()
	select {
	case <-a.done:
		t.Fatal("agent stopped before the active request completed")
	default:
	}
	unblock()
	waitShutdownSignal(t, a.done)
	batches := transport.snapshot()
	if len(batches) != 3 {
		t.Fatalf("got %d batches, want active, queued and final batches", len(batches))
	}
	assertFinalShutdownBatch(t, a, batches, gauges["Alloc"], pollCount)
}

func TestAgentParallelResponsesDoNotDuplicatePollCount(t *testing.T) {
	second, release := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(release) })
	transport := &shutdownTransport{handle: func(attempt int) (int, error) {
		if attempt == 1 {
			<-release
		}
		if attempt == 2 {
			close(second)
		}
		return http.StatusOK, nil
	}}
	a := newCountingAgent(transport, 2)
	cancel := startShutdownAgent(t, a, unblock)
	waitShutdownSignal(t, second)
	cancel()
	waitShutdownCollectors(t, a)
	gauges, pollCount := a.storage.Snapshot()
	unblock()
	waitShutdownSignal(t, a.done)
	batches := transport.snapshot()
	if len(batches) < 3 {
		t.Fatalf("got %d batches, want concurrent requests and a final batch", len(batches))
	}
	assertFinalShutdownBatch(t, a, batches, gauges["Alloc"], pollCount)
}

func TestAgentShutdownRecoversFailedBatch(t *testing.T) {
	failed := make(chan struct{})
	transport := &shutdownTransport{handle: func(attempt int) (int, error) {
		if attempt == 1 {
			close(failed)
			return http.StatusBadRequest, nil
		}
		return http.StatusOK, nil
	}}
	a := newCountingAgent(transport, 1)
	cancel := startShutdownAgent(t, a, nil)
	waitShutdownSignal(t, failed)
	cancel()
	waitShutdownSignal(t, a.done)
	gauges, pollCount := a.storage.Snapshot()
	batches := transport.snapshot()
	if len(batches) < 2 {
		t.Fatalf("got %d batches, want a failed request and recovery", len(batches))
	}
	assertFinalShutdownBatch(t, a, batches[1:], gauges["Alloc"], pollCount)
}

func TestAgentRecoversFailedCounterOnNextReport(t *testing.T) {
	second := make(chan struct{})
	transport := &shutdownTransport{handle: func(attempt int) (int, error) {
		if attempt == 1 {
			return http.StatusBadRequest, nil
		}
		if attempt == 2 {
			close(second)
		}
		return http.StatusOK, nil
	}}
	a := NewAgent(collectorFuncs{}, newShutdownSender(transport), time.Hour, 3*time.Millisecond, 1)
	a.storage.UpdateGauges(map[string]float64{"Alloc": 42})
	a.storage.AddPollCount()
	cancel := startShutdownAgent(t, a, nil)
	waitShutdownSignal(t, second)
	secondBatch := transport.snapshot()[1]
	counter, ok := findMetric(secondBatch, "PollCount", models.Counter)
	if !ok || counter.Delta == nil || *counter.Delta != 1 {
		t.Fatalf("next report PollCount = %+v, want recovered delta 1", counter)
	}
	cancel()
	waitShutdownSignal(t, a.done)
	assertFinalShutdownBatch(t, a, transport.snapshot()[1:], 42, 1)
}

func TestAgentFinalFlushRetriesAfterContextCancellation(t *testing.T) {
	transport := &shutdownTransport{handle: func(attempt int) (int, error) {
		if attempt == 1 {
			return http.StatusServiceUnavailable, nil
		}
		return http.StatusOK, nil
	}}
	sender := newShutdownSender(NewRetryRoundTripper(transport, []time.Duration{0}))
	a := NewAgent(collectorFuncs{}, sender, time.Hour, time.Hour, 1)
	a.storage.UpdateGauges(map[string]float64{"Alloc": 42})
	a.storage.AddPollCount()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := a.Run(ctx); err != nil {
		t.Fatal(err)
	}
	batches := transport.snapshot()
	if len(batches) != 2 {
		t.Fatalf("got %d attempts, want a retry", len(batches))
	}
	assertFinalShutdownBatch(t, a, batches[1:], 42, 1)
}

func TestAgentShutdownReturnsFinalDeliveryError(t *testing.T) {
	transport := &shutdownTransport{handle: func(int) (int, error) { return http.StatusBadRequest, nil }}
	a := NewAgent(collectorFuncs{}, newShutdownSender(transport), time.Hour, time.Hour, 1)
	a.storage.UpdateGauges(map[string]float64{"Alloc": 42})
	a.storage.AddPollCount()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	err := a.Run(ctx)
	if err == nil || !strings.Contains(err.Error(), "400") {
		t.Fatalf("shutdown error = %v, want failed final delivery", err)
	}
	if got := a.Stop(); !errors.Is(got, err) {
		t.Fatalf("Stop error = %v, want Run error %v", got, err)
	}
	if got := a.sender.(*Sender).lastPollCount; got != 0 {
		t.Fatalf("failed delivery confirmed PollCount %d", got)
	}
}

func TestAgentStopIsConcurrentAndIdempotent(t *testing.T) {
	transport := &shutdownTransport{}
	a := NewAgent(collectorFuncs{}, newShutdownSender(transport), time.Hour, time.Hour, 2)
	go a.Run(context.Background())
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if err := a.Stop(); err != nil {
				t.Error(err)
			}
		})
	}
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	waitShutdownSignal(t, done)
	if err := a.Stop(); err != nil {
		t.Fatal(err)
	}
	if len(transport.snapshot()) != 0 {
		t.Fatal("agent sent a batch despite having no collected data")
	}
}

// Package agent собирает метрики процесса и системы и отправляет их на сервер.
package agent

import (
	"context"
	"fmt"
	"sync"
	"time"
)

type sendJob struct {
	gauges    map[string]float64
	pollCount int64
	pollDelta int64
}

// MetricsCollector предоставляет снимки runtime- и системных метрик агента.
type MetricsCollector interface {
	// Collect собирает runtime-метрики и учитывается как один опрос PollCount.
	Collect() map[string]float64
	// CollectSystem собирает системные метрики без изменения PollCount.
	CollectSystem() map[string]float64
}

// Agent управляет периодическим сбором метрик и очередью отправки пакетов.
// Для экземпляра следует запустить Run один раз.
type Agent struct {
	collector    MetricsCollector
	sender       BatchSender
	storage      *Storage
	pollInterval time.Duration
	sendInterval time.Duration
	rateLimit    int
	jobs         chan sendJob
	stop         chan struct{}
	done         chan struct{}
	stopOnce     sync.Once
	collectors   sync.WaitGroup
	workers      sync.WaitGroup

	mu              sync.Mutex
	failedPollCount int64
	err             error
}

// NewAgent создаёт агент с указанными интервалами сбора и отправки.
// Интервалы должны быть положительными. rateLimit ограничивает число отправителей
// и размер очереди; значение меньше единицы заменяется единицей.
func NewAgent(c MetricsCollector, s BatchSender, pollInterval, sendInterval time.Duration, rateLimit int) *Agent {
	if rateLimit < 1 {
		rateLimit = 1
	}
	return &Agent{
		collector:    c,
		sender:       s,
		storage:      NewStorage(),
		pollInterval: pollInterval,
		sendInterval: sendInterval,
		rateLimit:    rateLimit,
		jobs:         make(chan sendJob, rateLimit),
		stop:         make(chan struct{}),
		done:         make(chan struct{}),
	}
}

func (a *Agent) collectLoop(ctx context.Context, collect func() map[string]float64, countPoll bool) {
	defer a.collectors.Done()
	ticker := time.NewTicker(a.pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.stop:
			return
		case <-ticker.C:
			if a.stopping(ctx) {
				return
			}
			a.storage.UpdateGauges(collect())
			if countPoll {
				a.storage.AddPollCount()
			}
		}
	}
}

func (a *Agent) worker() {
	defer a.workers.Done()
	for job := range a.jobs {
		a.mu.Lock()
		delta := job.pollDelta + a.failedPollCount
		a.failedPollCount = 0
		a.mu.Unlock()
		if err := a.sender.SendBatch(buildBatch(job.gauges, delta), job.pollCount); err != nil {
			a.mu.Lock()
			a.failedPollCount += delta
			a.mu.Unlock()
		}
	}
}

// Run запускает сборщиков и отправителей и блокирует выполнение до отмены ctx
// или вызова Stop. Затем дожидается начатого сбора, обрабатывает очередь и отправляет
// финальный снимок с неотправленным приращением PollCount. Сигнал остановки
// не отменяет активные отправки. Ошибка финальной доставки возвращается вызывающему коду.
func (a *Agent) Run(ctx context.Context) (err error) {
	defer func() {
		a.err = err
		close(a.done)
	}()

	a.collectors.Add(2)
	go a.collectLoop(ctx, a.collector.Collect, true)
	go a.collectLoop(ctx, a.collector.CollectSystem, false)

	a.workers.Add(a.rateLimit)
	for i := 0; i < a.rateLimit; i++ {
		go a.worker()
	}

	ticker := time.NewTicker(a.sendInterval)
	defer ticker.Stop()
	var queuedPollCount int64
	for {
		select {
		case <-ctx.Done():
			return a.finish(queuedPollCount)
		case <-a.stop:
			return a.finish(queuedPollCount)
		case <-ticker.C:
			if a.stopping(ctx) {
				return a.finish(queuedPollCount)
			}
			gauges, pollCount := a.storage.Snapshot()
			delta := pollCount - queuedPollCount
			job := sendJob{gauges: gauges, pollCount: pollCount, pollDelta: delta}
			select {
			case a.jobs <- job:
				queuedPollCount = pollCount
			case <-ctx.Done():
				return a.finish(queuedPollCount)
			case <-a.stop:
				return a.finish(queuedPollCount)
			}
		}
	}
}

func (a *Agent) stopping(ctx context.Context) bool {
	select {
	case <-ctx.Done():
		return true
	case <-a.stop:
		return true
	default:
		return false
	}
}

func (a *Agent) finish(queuedPollCount int64) error {
	a.collectors.Wait()
	close(a.jobs)
	a.workers.Wait()
	gauges, pollCount := a.storage.Snapshot()
	delta := pollCount - queuedPollCount + a.failedPollCount
	if len(gauges) == 0 && delta == 0 {
		return nil
	}
	if err := a.sender.SendBatch(buildBatch(gauges, delta), pollCount); err != nil {
		return fmt.Errorf("send final metrics: %w", err)
	}
	return nil
}

// Stop запрашивает остановку и возвращает результат Run после финальной доставки.
// Run должен быть запущен или запускаться параллельно. Повторные и одновременные
// вызовы Stop безопасны; экземпляр агента не предназначен для перезапуска.
func (a *Agent) Stop() error {
	a.stopOnce.Do(func() { close(a.stop) })
	<-a.done
	return a.err
}

package agent

import (
	"bytes"
	"crypto/rsa"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"

	"github.com/Vitaly898/metricsCollector/internal/compress"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
	"github.com/Vitaly898/metricsCollector/internal/hash"
	models "github.com/Vitaly898/metricsCollector/internal/model"
)

// Sender отправляет пакеты метрик и хранит последнее подтверждённое число опросов.
type Sender struct {
	baseURL       string
	client        *http.Client
	mu            sync.Mutex
	lastPollCount int64
	key           string
	publicKey     *rsa.PublicKey
}

// NewSender создаёт отправитель на POST baseURL/updates/ с gzip и повторами запросов.
// X-Real-IP содержит локальный IP HTTP-соединения с сервером без порта.
// Непустой key включает подпись JSON-тела в заголовке HashSHA256.
// Ненулевой publicKey включает шифрование тела после gzip; ключ нельзя изменять после вызова.
func NewSender(baseURL string, key string, publicKey *rsa.PublicKey) *Sender {
	return &Sender{
		baseURL:   baseURL,
		key:       key,
		publicKey: publicKey,
		client: &http.Client{
			Transport: NewRetryRoundTripper(&realIPRoundTripper{next: http.DefaultTransport}, defaultRetryIntervals),
		},
	}
}

func (s *Sender) trySendMetrics(metrics []models.Metrics) (int, error) {
	url := fmt.Sprintf("%s/updates/", s.baseURL)

	body, err := json.Marshal(metrics)
	if err != nil {
		return 0, err
	}

	payload, err := compress.Compress(body)
	if err != nil {
		return 0, err
	}
	if s.publicKey != nil {
		payload, err = cryptoutil.Encrypt(payload, s.publicKey)
		if err != nil {
			return 0, err
		}
	}

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader(payload))
	if err != nil {
		return 0, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set("Accept-Encoding", "gzip")
	if s.publicKey != nil {
		req.Header.Set(cryptoutil.EncryptionHeader, cryptoutil.EncryptionAlgorithm)
	}
	if s.key != "" {
		req.Header.Set("HashSHA256", hash.Compute(body, s.key))
	}

	resp, err := s.client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()

	return resp.StatusCode, nil
}

func (s *Sender) sendMetrics(metrics []models.Metrics) error {
	if len(metrics) == 0 {
		return nil
	}

	// Ретраи выполняются прозрачно внутри http.Client (см. retryRoundTripper).
	status, err := s.trySendMetrics(metrics)
	if err != nil {
		return fmt.Errorf("send metrics: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("send metrics: unexpected HTTP status %d", status)
	}
	return nil
}

// BuildBatch формирует независимый пакет gauge и приращение counter PollCount
// относительно последней успешной отправки. При сбросе счётчика приращением
// становится pollCount. Порядок gauge-метрик в пакете не определён.
func (s *Sender) BuildBatch(gauges map[string]float64, pollCount int64) []models.Metrics {
	s.mu.Lock()
	delta := pollCount - s.lastPollCount
	if delta < 0 {
		delta = pollCount
	}
	s.mu.Unlock()
	return buildBatch(gauges, delta)
}

func buildBatch(gauges map[string]float64, delta int64) []models.Metrics {
	metrics := make([]models.Metrics, 0, len(gauges)+1)
	// Each metric needs a stable pointer; one backing array replaces a heap object per gauge.
	values := make([]float64, len(gauges))
	i := 0
	for metric, val := range gauges {
		values[i] = val
		metrics = append(metrics, models.Metrics{
			ID:    metric,
			MType: models.Gauge,
			Value: &values[i],
		})
		i++
	}

	d := delta
	metrics = append(metrics, models.Metrics{
		ID:    "PollCount",
		MType: models.Counter,
		Delta: &d,
	})
	return metrics
}

// SendBatch отправляет готовый пакет и при успехе запоминает pollCount.
// Ошибка доставки возвращается и не меняет подтверждённый счётчик.
// Пустой пакет считается успешным.
func (s *Sender) SendBatch(metrics []models.Metrics, pollCount int64) error {
	if err := s.sendMetrics(metrics); err != nil {
		return err
	}
	s.mu.Lock()
	s.lastPollCount = pollCount
	s.mu.Unlock()
	return nil
}

// Send формирует пакет через BuildBatch и возвращает результат SendBatch.
func (s *Sender) Send(gauges map[string]float64, pollCount int64) error {
	return s.SendBatch(s.BuildBatch(gauges, pollCount), pollCount)
}

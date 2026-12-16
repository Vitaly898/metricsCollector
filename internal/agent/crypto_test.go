package agent

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/Vitaly898/metricsCollector/internal/compress"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
	"github.com/Vitaly898/metricsCollector/internal/hash"
	models "github.com/Vitaly898/metricsCollector/internal/model"
)

const cryptoRetrySigningKey = "retry-secret"

type cryptoRoundTripperFunc func(*http.Request) (*http.Response, error)

func (f cryptoRoundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func decodeEncryptedBatch(t *testing.T, body []byte, header http.Header, key *rsa.PrivateKey) []models.Metrics {
	t.Helper()
	if got := header.Get(cryptoutil.EncryptionHeader); got != cryptoutil.EncryptionAlgorithm {
		t.Fatalf("encryption header = %q", got)
	}
	compressed, err := cryptoutil.Decrypt(body, key)
	if err != nil {
		t.Fatal(err)
	}
	plaintext, err := compress.Decompress(compressed)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := header.Get("HashSHA256"), hash.Compute(plaintext, cryptoRetrySigningKey); got != want {
		t.Fatalf("signature = %q, want %q", got, want)
	}
	var metrics []models.Metrics
	if err := json.Unmarshal(plaintext, &metrics); err != nil {
		t.Fatal(err)
	}
	return metrics
}

func TestEncryptedSenderRetries(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, networkError := range []bool{false, true} {
		name := "HTTP 503"
		if networkError {
			name = "network error"
		}
		t.Run(name, func(t *testing.T) {
			var bodies [][]byte
			var headers []http.Header
			transport := cryptoRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				body, err := io.ReadAll(req.Body)
				_ = req.Body.Close()
				if err != nil {
					return nil, err
				}
				bodies = append(bodies, body)
				headers = append(headers, req.Header.Clone())
				if len(bodies) == 1 {
					if networkError {
						return nil, errors.New("temporary network error")
					}
					return errorResponse(http.StatusServiceUnavailable), nil
				}
				return okResponse(), nil
			})
			sender := NewSender("http://localhost:8080", cryptoRetrySigningKey, &key.PublicKey)
			sender.client.Transport = NewRetryRoundTripper(transport, []time.Duration{0})
			if err := sender.Send(map[string]float64{"Alloc": 42}, 7); err != nil {
				t.Fatal(err)
			}
			if len(bodies) != 2 || sender.lastPollCount != 7 {
				t.Fatalf("attempts = %d, confirmed PollCount = %d, want 2 and 7", len(bodies), sender.lastPollCount)
			}
			if !bytes.Equal(bodies[0], bodies[1]) || !reflect.DeepEqual(headers[0], headers[1]) {
				t.Fatal("retry changed the encrypted request body or headers")
			}
			metrics := decodeEncryptedBatch(t, bodies[1], headers[1], key)
			counter, ok := findMetric(metrics, "PollCount", models.Counter)
			if !ok || counter.Delta == nil || *counter.Delta != 7 {
				t.Fatalf("retried PollCount = %+v, want delta 7", counter)
			}
			gauge, ok := findMetric(metrics, "Alloc", models.Gauge)
			if !ok || gauge.Value == nil || *gauge.Value != 42 {
				t.Fatalf("retried Alloc = %+v, want value 42", gauge)
			}
		})
	}
}

func TestEncryptedSenderRetainsUnconfirmedPollCount(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name         string
		status       int
		wantAttempts int
	}{
		{name: "HTTP 400 is not retried", status: http.StatusBadRequest, wantAttempts: 1},
		{name: "HTTP 403 is not retried", status: http.StatusForbidden, wantAttempts: 1},
		{name: "HTTP 503 exhausts retries", status: http.StatusServiceUnavailable, wantAttempts: 2},
	} {
		t.Run(tt.name, func(t *testing.T) {
			attempts := 0
			reject := true
			var lastBody []byte
			var lastHeader http.Header
			transport := cryptoRoundTripperFunc(func(req *http.Request) (*http.Response, error) {
				attempts++
				body, err := io.ReadAll(req.Body)
				_ = req.Body.Close()
				if err != nil {
					return nil, err
				}
				lastBody, lastHeader = body, req.Header.Clone()
				if reject {
					return errorResponse(tt.status), nil
				}
				return okResponse(), nil
			})
			sender := NewSender("http://localhost:8080", cryptoRetrySigningKey, &key.PublicKey)
			sender.client.Transport = NewRetryRoundTripper(transport, []time.Duration{0})
			if err := sender.Send(map[string]float64{"Alloc": 42}, 7); err == nil {
				t.Fatal("rejected batch returned no error")
			}
			if attempts != tt.wantAttempts || sender.lastPollCount != 0 {
				t.Fatalf("attempts = %d, confirmed PollCount = %d, want %d and 0", attempts, sender.lastPollCount, tt.wantAttempts)
			}
			reject = false
			if err := sender.Send(map[string]float64{"Alloc": 43}, 9); err != nil {
				t.Fatal(err)
			}
			if attempts != tt.wantAttempts+1 || sender.lastPollCount != 9 {
				t.Fatalf("recovery attempts = %d, confirmed PollCount = %d", attempts, sender.lastPollCount)
			}
			metrics := decodeEncryptedBatch(t, lastBody, lastHeader, key)
			counter, ok := findMetric(metrics, "PollCount", models.Counter)
			if !ok || counter.Delta == nil || *counter.Delta != 9 {
				t.Fatalf("recovered PollCount = %+v, want delta 9", counter)
			}
		})
	}
}

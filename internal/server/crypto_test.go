package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"go.uber.org/zap"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/compress"
	"github.com/Vitaly898/metricsCollector/internal/config"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
	"github.com/Vitaly898/metricsCollector/internal/hash"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func newCryptoKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func encryptRequestBody(t *testing.T, data []byte, key *rsa.PrivateKey) []byte {
	t.Helper()
	compressed, err := compress.Compress(data)
	if err != nil {
		t.Fatal(err)
	}
	encrypted, err := cryptoutil.Encrypt(compressed, &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return encrypted
}

func TestEncryptedSenderPipeline(t *testing.T) {
	key := newCryptoKey(t)
	for _, signingKey := range []string{"", "secret"} {
		name := "without HMAC"
		if signingKey != "" {
			name = "with HMAC"
		}
		t.Run(name, func(t *testing.T) {
			store := storage.NewMemStorage()
			srv := New(config.Config{Key: signingKey}, store, zap.NewNop(), nil, key)
			type wireRequest struct {
				body   []byte
				header http.Header
				err    error
			}
			requests := make(chan wireRequest, 8)
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				_ = r.Body.Close()
				requests <- wireRequest{body: body, header: r.Header.Clone(), err: err}
				r.Body = io.NopCloser(bytes.NewReader(body))
				srv.httpServer.Handler.ServeHTTP(w, r)
			}))
			defer httpServer.Close()
			sender := agent.NewSender(httpServer.URL, signingKey, &key.PublicKey)
			for _, tt := range []struct {
				gauge     float64
				pollCount int64
			}{{123.5, 3}, {222.5, 5}} {
				if err := sender.Send(map[string]float64{"Alloc": tt.gauge}, tt.pollCount); err != nil {
					t.Fatal(err)
				}
				select {
				case request := <-requests:
					if request.err != nil {
						t.Fatal(request.err)
					}
					if request.header.Get("X-Content-Encryption") != "RSA-OAEP-SHA256-AES-256-GCM" {
						t.Fatal("request encryption header is missing or incorrect")
					}
					if request.header.Get("Content-Encoding") != "gzip" || request.header.Get("Content-Type") != "application/json" {
						t.Fatal("request gzip or JSON headers are missing")
					}
					decrypted, err := cryptoutil.Decrypt(request.body, key)
					if err != nil {
						t.Fatalf("request body is not encrypted: %v", err)
					}
					jsonBody, err := compress.Decompress(decrypted)
					if err != nil {
						t.Fatalf("decrypted body is not gzip: %v", err)
					}
					wantHash := ""
					if signingKey != "" {
						wantHash = hash.Compute(jsonBody, signingKey)
					}
					if got := request.header.Get("HashSHA256"); got != wantHash {
						t.Errorf("HashSHA256 = %q, want %q", got, wantHash)
					}
				default:
					t.Fatal("sender made no HTTP request")
				}
				if got, ok := store.GetGauge("Alloc"); !ok || got != tt.gauge {
					t.Errorf("stored Alloc = %v, found = %v, want %v", got, ok, tt.gauge)
				}
				if got, ok := store.GetCounter("PollCount"); !ok || got != tt.pollCount {
					t.Errorf("stored PollCount = %v, found = %v, want %v", got, ok, tt.pollCount)
				}
			}
		})
	}
}

func TestEncryptedRequestsRejectInvalidInput(t *testing.T) {
	key, otherKey := newCryptoKey(t), newCryptoKey(t)
	body := []byte(`[{"id":"Alloc","type":"gauge","value":123.5}]`)
	encrypted := encryptRequestBody(t, body, key)
	damaged := bytes.Clone(encrypted)
	damaged[len(damaged)-1] ^= 0xff
	tests := []struct {
		name         string
		body         []byte
		noPrivateKey bool
		algorithm    string
		invalidHash  bool
	}{
		{name: "no private key", body: encrypted, noPrivateKey: true},
		{name: "unknown algorithm", body: encrypted, algorithm: "unknown"},
		{name: "empty body"},
		{name: "plaintext marked encrypted", body: body},
		{name: "truncated body", body: encrypted[:len(encrypted)-1]},
		{name: "changed authentication tag", body: damaged},
		{name: "wrong key", body: encryptRequestBody(t, body, otherKey)},
		{name: "invalid HMAC", body: encrypted, invalidHash: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			if err := store.UpdateGauge("Alloc", 1); err != nil {
				t.Fatal(err)
			}
			events := 0
			observer := auditObserverFunc(func(context.Context, audit.Event) error { events++; return nil })
			privateKey := key
			if tt.noPrivateKey {
				privateKey = nil
			}
			srv := New(config.Config{Key: "secret"}, store, zap.NewNop(), audit.NewPublisher(observer), privateKey)
			req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(tt.body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", "gzip")
			algorithm := cryptoutil.EncryptionAlgorithm
			if tt.algorithm != "" {
				algorithm = tt.algorithm
			}
			req.Header.Set(cryptoutil.EncryptionHeader, algorithm)
			signature := hash.Compute(body, "secret")
			if tt.invalidHash {
				signature = "invalid"
			}
			req.Header.Set("HashSHA256", signature)
			rec := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %q", rec.Code, rec.Body.String())
			}
			if got, _ := store.GetGauge("Alloc"); got != 1 || events != 0 {
				t.Fatalf("failed request changed storage or audit: Alloc = %v, events = %d", got, events)
			}
		})
	}
}

func TestPlainRequestsWithPrivateKey(t *testing.T) {
	key := newCryptoKey(t)
	for _, gzipRequest := range []bool{false, true} {
		name := "JSON"
		if gzipRequest {
			name = "gzip"
		}
		t.Run(name, func(t *testing.T) {
			store := storage.NewMemStorage()
			srv := New(config.Config{}, store, zap.NewNop(), nil, key)
			body := []byte(`[{"id":"Alloc","type":"gauge","value":123.5}]`)
			if gzipRequest {
				var err error
				body, err = compress.Compress(body)
				if err != nil {
					t.Fatal(err)
				}
			}
			req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			if gzipRequest {
				req.Header.Set("Content-Encoding", "gzip")
			}
			rec := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(rec, req)
			if got, ok := store.GetGauge("Alloc"); rec.Code != http.StatusOK || !ok || got != 123.5 {
				t.Fatalf("plain update failed: status = %d, Alloc = %v, found = %v", rec.Code, got, ok)
			}
			rec = httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/value/gauge/Alloc", nil))
			if rec.Code != http.StatusOK || rec.Body.String() != "123.5" {
				t.Fatalf("plain read failed: status = %d, body = %q", rec.Code, rec.Body.String())
			}
		})
	}
}

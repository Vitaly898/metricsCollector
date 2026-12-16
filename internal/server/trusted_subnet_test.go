package server

import (
	"context"
	"crypto/rsa"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"go.uber.org/zap"

	"github.com/Vitaly898/metricsCollector/internal/agent"
	"github.com/Vitaly898/metricsCollector/internal/audit"
	"github.com/Vitaly898/metricsCollector/internal/config"
	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
	"github.com/Vitaly898/metricsCollector/internal/storage"
)

func TestTrustedSubnetUpdateRoutes(t *testing.T) {
	for _, route := range []struct {
		name        string
		path        string
		body        string
		wantGauge   float64
		wantCounter int64
	}{
		{name: "URL gauge", path: "/update/gauge/Alloc/12.5", wantGauge: 12.5, wantCounter: 2},
		{name: "URL counter", path: "/update/counter/PollCount/7", wantGauge: 1, wantCounter: 9},
		{
			name: "JSON without slash", path: "/update", body: `{"id":"Alloc","type":"gauge","value":12.5}`,
			wantGauge: 12.5, wantCounter: 2,
		},
		{
			name: "JSON with slash", path: "/update/", body: `{"id":"PollCount","type":"counter","delta":7}`,
			wantGauge: 1, wantCounter: 9,
		},
		{
			name: "batch", path: "/updates/",
			body:      `[{"id":"Alloc","type":"gauge","value":12.5},{"id":"PollCount","type":"counter","delta":7}]`,
			wantGauge: 12.5, wantCounter: 9,
		},
	} {
		for _, access := range []struct {
			name    string
			subnet  string
			ip      string
			allowed bool
		}{
			{name: "trusted", subnet: "192.168.1.0/24", ip: "192.168.1.42", allowed: true},
			{name: "untrusted", subnet: "192.168.1.0/24", ip: "203.0.113.1"},
			{name: "missing header", subnet: "192.168.1.0/24"},
			{name: "invalid header", subnet: "192.168.1.0/24", ip: "invalid"},
			{name: "disabled without header", allowed: true},
			{name: "disabled with invalid header", ip: "invalid", allowed: true},
		} {
			t.Run(route.name+"/"+access.name, func(t *testing.T) {
				store := storage.NewMemStorage()
				if err := store.UpdateGauge("Alloc", 1); err != nil {
					t.Fatal(err)
				}
				if err := store.UpdateCounter("PollCount", 2); err != nil {
					t.Fatal(err)
				}
				events := 0
				observer := auditObserverFunc(func(context.Context, audit.Event) error { events++; return nil })
				srv := New(config.Config{TrustedSubnet: access.subnet}, store, zap.NewNop(), audit.NewPublisher(observer), nil)
				req := httptest.NewRequest(http.MethodPost, route.path, strings.NewReader(route.body))
				req.RemoteAddr = "192.168.1.1:1234"
				if access.allowed {
					req.RemoteAddr = "203.0.113.1:1234"
				}
				if access.ip != "" {
					req.Header.Set("X-Real-IP", access.ip)
				}
				rec := httptest.NewRecorder()
				srv.httpServer.Handler.ServeHTTP(rec, req)
				wantStatus, wantEvents := http.StatusForbidden, 0
				wantGauge, wantCounter := float64(1), int64(2)
				if access.allowed {
					wantStatus, wantEvents = http.StatusOK, 1
					wantGauge, wantCounter = route.wantGauge, route.wantCounter
				}
				if rec.Code != wantStatus {
					t.Fatalf("status = %d, want %d; body = %q", rec.Code, wantStatus, rec.Body.String())
				}
				if got, _ := store.GetGauge("Alloc"); got != wantGauge {
					t.Errorf("Alloc = %v, want %v", got, wantGauge)
				}
				if got, _ := store.GetCounter("PollCount"); got != wantCounter {
					t.Errorf("PollCount = %d, want %d", got, wantCounter)
				}
				if events != wantEvents {
					t.Errorf("audit events = %d, want %d", events, wantEvents)
				}
			})
		}
	}
}

type subnetRequestBody struct {
	reads int
}

func (b *subnetRequestBody) Read([]byte) (int, error) {
	b.reads++
	return 0, io.EOF
}

func (b *subnetRequestBody) Close() error { return nil }

func TestTrustedSubnetRejectsBeforeBodyProcessing(t *testing.T) {
	srv := New(config.Config{TrustedSubnet: "192.168.1.0/24", Key: "secret"}, storage.NewMemStorage(), zap.NewNop(), nil, nil)
	for _, header := range []struct {
		name  string
		value string
	}{
		{name: "Content-Encoding", value: "gzip"},
		{name: cryptoutil.EncryptionHeader, value: cryptoutil.EncryptionAlgorithm},
		{name: "HashSHA256", value: "invalid"},
	} {
		t.Run(header.name, func(t *testing.T) {
			body := &subnetRequestBody{}
			req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
			req.Body = body
			req.Header.Set("X-Real-IP", "203.0.113.1")
			req.Header.Set(header.name, header.value)
			rec := httptest.NewRecorder()
			srv.httpServer.Handler.ServeHTTP(rec, req)
			if rec.Code != http.StatusForbidden || body.reads != 0 {
				t.Fatalf("status = %d, body reads = %d; want 403, 0", rec.Code, body.reads)
			}
		})
	}
}

func TestTrustedSubnetAllowsReadRequests(t *testing.T) {
	store := storage.NewMemStorage()
	if err := store.UpdateGauge("Alloc", 12.5); err != nil {
		t.Fatal(err)
	}
	srv := New(config.Config{TrustedSubnet: "192.168.1.0/24"}, store, zap.NewNop(), nil, nil)
	for _, route := range []struct {
		method string
		path   string
		body   string
	}{
		{method: http.MethodGet, path: "/"},
		{method: http.MethodGet, path: "/ping"},
		{method: http.MethodGet, path: "/value/gauge/Alloc"},
		{method: http.MethodPost, path: "/value", body: `{"id":"Alloc","type":"gauge"}`},
		{method: http.MethodPost, path: "/value/", body: `{"id":"Alloc","type":"gauge"}`},
	} {
		for _, ip := range []string{"", "203.0.113.1"} {
			t.Run(route.method+" "+route.path+"/"+ip, func(t *testing.T) {
				req := httptest.NewRequest(route.method, route.path, strings.NewReader(route.body))
				if ip != "" {
					req.Header.Set("X-Real-IP", ip)
				}
				rec := httptest.NewRecorder()
				srv.httpServer.Handler.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("status = %d, want 200; body = %q", rec.Code, rec.Body.String())
				}
			})
		}
	}
}

func TestTrustedSubnetSenderPipeline(t *testing.T) {
	key := newCryptoKey(t)
	for _, transport := range []struct {
		name       string
		signingKey string
		privateKey *rsa.PrivateKey
	}{
		{name: "gzip"},
		{name: "gzip and HMAC", signingKey: "secret"},
		{name: "encrypted gzip", privateKey: key},
		{name: "encrypted gzip and HMAC", signingKey: "secret", privateKey: key},
	} {
		for _, access := range []struct {
			name    string
			subnet  string
			allowed bool
		}{
			{name: "trusted", subnet: "127.0.0.0/8", allowed: true},
			{name: "untrusted", subnet: "192.0.2.0/24"},
			{name: "disabled", allowed: true},
		} {
			t.Run(transport.name+"/"+access.name, func(t *testing.T) {
				store := storage.NewMemStorage()
				srv := New(config.Config{TrustedSubnet: access.subnet, Key: transport.signingKey}, store, zap.NewNop(), nil, transport.privateKey)
				var requests atomic.Int32
				httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					requests.Add(1)
					srv.httpServer.Handler.ServeHTTP(w, r)
				}))
				defer httpServer.Close()
				var publicKey *rsa.PublicKey
				if transport.privateKey != nil {
					publicKey = &transport.privateKey.PublicKey
				}
				sender := agent.NewSender(httpServer.URL, transport.signingKey, publicKey)
				err := sender.Send(map[string]float64{"Alloc": 12.5}, 7)
				if access.allowed {
					if err != nil {
						t.Fatal(err)
					}
					if got, ok := store.GetGauge("Alloc"); !ok || got != 12.5 {
						t.Errorf("Alloc = %v, found = %v; want 12.5, true", got, ok)
					}
					if got, ok := store.GetCounter("PollCount"); !ok || got != 7 {
						t.Errorf("PollCount = %d, found = %v; want 7, true", got, ok)
					}
				} else {
					if err == nil || !strings.Contains(err.Error(), "HTTP status 403") {
						t.Fatalf("error = %v, want HTTP 403", err)
					}
					if _, ok := store.GetGauge("Alloc"); ok {
						t.Error("forbidden request saved Alloc")
					}
					if _, ok := store.GetCounter("PollCount"); ok {
						t.Error("forbidden request saved PollCount")
					}
				}
				if got := requests.Load(); got != 1 {
					t.Errorf("requests = %d, want 1", got)
				}
			})
		}
	}
}

package agent

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"

	models "github.com/Vitaly898/metricsCollector/internal/model"
)

func TestSenderRealIPHeader(t *testing.T) {
	for _, network := range []struct {
		name string
		addr string
	}{
		{name: "tcp4", addr: "127.0.0.1:0"},
		{name: "tcp6", addr: "[::1]:0"},
	} {
		t.Run(network.name, func(t *testing.T) {
			listener, err := net.Listen(network.name, network.addr)
			if err != nil {
				if network.name == "tcp6" {
					t.Skipf("IPv6 loopback unavailable: %v", err)
				}
				t.Fatal(err)
			}
			type receivedRequest struct {
				ips        []string
				remoteAddr string
			}
			const parallel = 8
			requests := make(chan receivedRequest, parallel+3)
			var attempts atomic.Int32
			server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				_, _ = io.Copy(io.Discard, r.Body)
				_ = r.Body.Close()
				requests <- receivedRequest{ips: r.Header.Values("X-Real-IP"), remoteAddr: r.RemoteAddr}
				if attempts.Add(1) == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				w.WriteHeader(http.StatusOK)
			}))
			_ = server.Listener.Close()
			server.Listener = listener
			server.Start()
			defer server.Close()

			sender := NewSender(server.URL, "", nil)
			batch := []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: new(42.0)}}
			// The first send retries; the next send can reuse its connection.
			for range 2 {
				if err := sender.SendBatch(batch, 0); err != nil {
					t.Fatal(err)
				}
			}
			var workers sync.WaitGroup
			errs := make(chan error, parallel)
			for range parallel {
				workers.Go(func() { errs <- sender.SendBatch(batch, 0) })
			}
			workers.Wait()
			close(errs)
			for err := range errs {
				if err != nil {
					t.Fatal(err)
				}
			}
			if got := len(requests); got != parallel+3 {
				t.Fatalf("requests = %d, want %d including retry", got, parallel+3)
			}
			close(requests)
			for request := range requests {
				peer, _, err := net.SplitHostPort(request.remoteAddr)
				if err != nil {
					t.Fatal(err)
				}
				if len(request.ips) != 1 {
					t.Fatalf("X-Real-IP = %v, want one IP", request.ips)
				}
				ip := net.ParseIP(request.ips[0])
				if ip == nil || !ip.Equal(net.ParseIP(peer)) {
					t.Errorf("X-Real-IP = %q, want peer IP %q", request.ips[0], peer)
				}
			}
		})
	}
}

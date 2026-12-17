package agent

import (
	"net"
	"net/http"
	"net/http/httptrace"
)

type realIPRoundTripper struct {
	next http.RoundTripper
}

func (rt *realIPRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	// Each attempt owns its headers, including when a connection is reused.
	attempt := req.Clone(req.Context())
	trace := &httptrace.ClientTrace{
		// GotConn runs before the transport writes the request headers.
		GotConn: func(info httptrace.GotConnInfo) {
			if addr, ok := info.Conn.LocalAddr().(*net.TCPAddr); ok {
				attempt.Header.Set("X-Real-IP", addr.IP.String())
			}
		},
	}
	attempt = attempt.WithContext(httptrace.WithClientTrace(attempt.Context(), trace))
	return rt.next.RoundTrip(attempt)
}

package middleware

import (
	"bytes"
	"crypto/rsa"
	"io"
	"net/http"

	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

// DecryptMiddleware расшифровывает запросы с заголовком cryptoutil.EncryptionHeader.
// Выполняется перед GzipMiddleware и HashMiddleware. Обычные запросы пропускаются;
// неизвестный алгоритм, отсутствие privateKey и неверный шифротекст дают HTTP 400.
func DecryptMiddleware(privateKey *rsa.PrivateKey) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			algorithm := r.Header.Get(cryptoutil.EncryptionHeader)
			if algorithm == "" {
				next.ServeHTTP(w, r)
				return
			}
			if algorithm != cryptoutil.EncryptionAlgorithm || privateKey == nil {
				http.Error(w, "unsupported request encryption", http.StatusBadRequest)
				return
			}
			body, err := io.ReadAll(r.Body)
			_ = r.Body.Close()
			if err != nil {
				http.Error(w, "failed to read encrypted body", http.StatusBadRequest)
				return
			}
			plaintext, err := cryptoutil.Decrypt(body, privateKey)
			if err != nil {
				http.Error(w, "invalid encrypted request", http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(plaintext))
			r.ContentLength = int64(len(plaintext))
			r.Header.Del("Content-Length")
			r.Header.Del(cryptoutil.EncryptionHeader)
			next.ServeHTTP(w, r)
		})
	}
}

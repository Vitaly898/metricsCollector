package middleware

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

type trackedCryptoBody struct {
	io.Reader
	closed bool
}

func (b *trackedCryptoBody) Close() error {
	b.closed = true
	return nil
}

type failedCryptoReader struct{}

func (failedCryptoReader) Read([]byte) (int, error) {
	return 0, errors.New("body read failed")
}

func TestDecryptMiddlewareReplacesBody(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	plaintext := []byte("compressed metrics")
	encrypted, err := cryptoutil.Encrypt(plaintext, &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	body := &trackedCryptoBody{Reader: bytes.NewReader(encrypted)}
	req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
	req.Body = body
	req.ContentLength = int64(len(encrypted))
	req.Header.Set("Content-Length", strconv.Itoa(len(encrypted)))
	req.Header.Set("Content-Encoding", "gzip")
	req.Header.Set(cryptoutil.EncryptionHeader, cryptoutil.EncryptionAlgorithm)
	called := false
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		got, err := io.ReadAll(r.Body)
		if err != nil || !bytes.Equal(got, plaintext) {
			t.Errorf("decrypted body = %q, error = %v", got, err)
		}
		if !body.closed {
			t.Error("encrypted body was not closed")
		}
		if r.ContentLength != int64(len(plaintext)) || r.Header.Get("Content-Length") != "" {
			t.Error("encrypted Content-Length was not replaced")
		}
		if r.Header.Get(cryptoutil.EncryptionHeader) != "" || r.Header.Get("Content-Encoding") != "gzip" {
			t.Error("headers do not describe the decrypted gzip body")
		}
		w.WriteHeader(http.StatusNoContent)
	})
	rec := httptest.NewRecorder()
	DecryptMiddleware(key)(next).ServeHTTP(rec, req)
	if !called || rec.Code != http.StatusNoContent {
		t.Fatalf("next called = %v, status = %d", called, rec.Code)
	}
}

func TestDecryptMiddlewareReadError(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	body := &trackedCryptoBody{Reader: failedCryptoReader{}}
	req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
	req.Body = body
	req.Header.Set(cryptoutil.EncryptionHeader, cryptoutil.EncryptionAlgorithm)
	called := false
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })
	rec := httptest.NewRecorder()
	DecryptMiddleware(key)(next).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest || called || !body.closed {
		t.Fatalf("status = %d, next called = %v, body closed = %v", rec.Code, called, body.closed)
	}
}

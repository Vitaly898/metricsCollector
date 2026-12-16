package cryptoutil_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

func generateRSAKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func writeKeyFile(t *testing.T, data []byte) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "key.pem")
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadRSAKeys(t *testing.T) {
	key := generateRSAKey(t)
	pkix, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	pkcs8, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	for _, block := range []*pem.Block{
		{Type: "PUBLIC KEY", Bytes: pkix},
		{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&key.PublicKey)},
	} {
		t.Run(block.Type, func(t *testing.T) {
			data := append(pem.EncodeToMemory(block), '\n', ' ', '\t')
			loaded, err := cryptoutil.LoadPublicKey(writeKeyFile(t, data))
			if err != nil {
				t.Fatal(err)
			}
			if !loaded.Equal(&key.PublicKey) {
				t.Fatal("loaded public key differs from the original")
			}
		})
	}
	for _, block := range []*pem.Block{
		{Type: "PRIVATE KEY", Bytes: pkcs8},
		{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)},
	} {
		t.Run(block.Type, func(t *testing.T) {
			loaded, err := cryptoutil.LoadPrivateKey(writeKeyFile(t, pem.EncodeToMemory(block)))
			if err != nil {
				t.Fatal(err)
			}
			if !loaded.Equal(key) {
				t.Fatal("loaded private key differs from the original")
			}
			if err := loaded.Validate(); err != nil {
				t.Fatalf("loaded private key is invalid: %v", err)
			}
		})
	}
}

func TestLoadKeysRejectInvalidFiles(t *testing.T) {
	rsaKey := generateRSAKey(t)
	otherKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	otherPublic, err := x509.MarshalPKIXPublicKey(&otherKey.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	otherPrivate, err := x509.MarshalPKCS8PrivateKey(otherKey)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name  string
		load  func(string) error
		types []string
		other []byte
		valid []byte
	}{
		{
			name: "public",
			load: func(path string) error {
				key, err := cryptoutil.LoadPublicKey(path)
				if err != nil && key != nil {
					t.Error("failed public key load returned a key")
				}
				return err
			},
			types: []string{"PUBLIC KEY", "RSA PUBLIC KEY"},
			other: otherPublic,
			valid: x509.MarshalPKCS1PublicKey(&rsaKey.PublicKey),
		},
		{
			name: "private",
			load: func(path string) error {
				key, err := cryptoutil.LoadPrivateKey(path)
				if err != nil && key != nil {
					t.Error("failed private key load returned a key")
				}
				return err
			},
			types: []string{"PRIVATE KEY", "RSA PRIVATE KEY"},
			other: otherPrivate,
			valid: x509.MarshalPKCS1PrivateKey(rsaKey),
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Run("missing file", func(t *testing.T) {
				err := tt.load(filepath.Join(t.TempDir(), "missing.pem"))
				if !errors.Is(err, os.ErrNotExist) {
					t.Fatalf("error = %v, want os.ErrNotExist", err)
				}
			})
			validPEM := pem.EncodeToMemory(&pem.Block{Type: tt.types[1], Bytes: tt.valid})
			inputs := []struct {
				name string
				data []byte
			}{
				{name: "empty file"},
				{name: "not PEM", data: []byte("not a key")},
				{name: "multiple blocks", data: append(append([]byte{}, validPEM...), validPEM...)},
				{name: "trailing garbage", data: append(append([]byte{}, validPEM...), []byte("garbage")...)},
				{name: "wrong algorithm", data: pem.EncodeToMemory(&pem.Block{Type: tt.types[0], Bytes: tt.other})},
				{name: "wrong PEM type", data: pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: tt.other})},
				{name: "encrypted PKCS8", data: pem.EncodeToMemory(&pem.Block{Type: "ENCRYPTED PRIVATE KEY", Bytes: tt.other})},
				{
					name: "legacy encrypted PEM",
					data: pem.EncodeToMemory(&pem.Block{
						Type: tt.types[1], Bytes: tt.valid,
						Headers: map[string]string{"Proc-Type": "4,ENCRYPTED"},
					}),
				},
			}
			for _, blockType := range tt.types {
				inputs = append(inputs, struct {
					name string
					data []byte
				}{name: "invalid " + blockType, data: pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: []byte("invalid DER")})})
			}
			for _, input := range inputs {
				t.Run(input.name, func(t *testing.T) {
					if err := tt.load(writeKeyFile(t, input.data)); err == nil {
						t.Fatal("invalid key was accepted")
					}
				})
			}
		})
	}
}

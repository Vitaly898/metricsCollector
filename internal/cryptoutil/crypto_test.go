package cryptoutil_test

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"strconv"
	"testing"

	"github.com/Vitaly898/metricsCollector/internal/cryptoutil"
)

func TestEncryptRoundTrip(t *testing.T) {
	key := generateRSAKey(t)
	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty"},
		{name: "JSON", data: []byte(`[{"id":"Alloc","type":"gauge","value":123.5}]`)},
		{name: "large batch", data: bytes.Repeat([]byte("метрики"), 100000)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			encrypted, err := cryptoutil.Encrypt(tt.data, &key.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			snapshot := bytes.Clone(encrypted)
			decrypted, err := cryptoutil.Decrypt(encrypted, key)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(decrypted, tt.data) {
				t.Fatal("decrypted message differs from the original")
			}
			if !bytes.Equal(encrypted, snapshot) {
				t.Fatal("decryption modified the encrypted message")
			}
		})
	}
}

func TestEncryptInteroperatesWithStandardLibrary(t *testing.T) {
	key := generateRSAKey(t)
	data := []byte("metrics with a fresh AES-256 key for every message")
	var previousAESKey []byte
	for range 2 {
		message, err := cryptoutil.Encrypt(data, &key.PublicKey)
		if err != nil {
			t.Fatal(err)
		}
		headerSize := 1 + key.Size()
		if len(message) < headerSize+12+16 || message[0] != 1 {
			t.Fatal("invalid version 1 message format")
		}
		aesKey, err := rsa.DecryptOAEP(sha256.New(), nil, key, message[1:headerSize], []byte("metricsCollector/encryption/v1"))
		if err != nil {
			t.Fatal(err)
		}
		if len(aesKey) != 32 {
			t.Fatalf("AES key has %d bytes, want 32", len(aesKey))
		}
		if bytes.Equal(aesKey, previousAESKey) {
			t.Fatal("AES key was reused for a different message")
		}
		previousAESKey = aesKey
		block, err := aes.NewCipher(aesKey)
		if err != nil {
			t.Fatal(err)
		}
		gcm, err := cipher.NewGCM(block)
		if err != nil {
			t.Fatal(err)
		}
		nonce := message[headerSize : headerSize+gcm.NonceSize()]
		plaintext, err := gcm.Open(nil, nonce, message[headerSize+gcm.NonceSize():], message[:headerSize])
		if err != nil || !bytes.Equal(plaintext, data) {
			t.Fatalf("standard AES-GCM decryption failed: %v", err)
		}
	}
}

func TestDecryptStandardLibraryMessage(t *testing.T) {
	key := generateRSAKey(t)
	data := []byte("independently encrypted metrics")
	for _, keySize := range []int{32, 16} {
		t.Run(strconv.Itoa(keySize), func(t *testing.T) {
			aesKey := make([]byte, keySize)
			if _, err := rand.Read(aesKey); err != nil {
				t.Fatal(err)
			}
			encryptedKey, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, &key.PublicKey, aesKey, []byte("metricsCollector/encryption/v1"))
			if err != nil {
				t.Fatal(err)
			}
			block, err := aes.NewCipher(aesKey)
			if err != nil {
				t.Fatal(err)
			}
			gcm, err := cipher.NewGCM(block)
			if err != nil {
				t.Fatal(err)
			}
			nonce := make([]byte, gcm.NonceSize())
			if _, err := rand.Read(nonce); err != nil {
				t.Fatal(err)
			}
			header := append([]byte{1}, encryptedKey...)
			sealed := gcm.Seal(nil, nonce, data, header)
			message := append(header, nonce...)
			message = append(message, sealed...)
			plaintext, err := cryptoutil.Decrypt(message, key)
			if keySize != 32 {
				if err == nil || plaintext != nil {
					t.Fatal("message with an AES-128 key was accepted")
				}
				return
			}
			if err != nil || !bytes.Equal(plaintext, data) {
				t.Fatalf("decryption of a standard library message failed: %v", err)
			}
		})
	}
}

func TestDecryptRejectsDamagedMessages(t *testing.T) {
	key := generateRSAKey(t)
	message, err := cryptoutil.Encrypt([]byte("metrics"), &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	changedByte := func(offset int) []byte {
		changed := bytes.Clone(message)
		changed[offset] ^= 0xff
		return changed
	}
	headerSize := 1 + key.Size()
	tests := []struct {
		name string
		data []byte
	}{
		{name: "empty"},
		{name: "unsupported version", data: changedByte(0)},
		{name: "only version", data: message[:1]},
		{name: "truncated RSA key", data: message[:headerSize-1]},
		{name: "missing nonce and ciphertext", data: message[:headerSize]},
		{name: "truncated nonce", data: message[:headerSize+5]},
		{name: "truncated tag", data: message[:len(message)-1]},
		{name: "changed RSA key", data: changedByte(1)},
		{name: "changed nonce", data: changedByte(headerSize)},
		{name: "changed ciphertext", data: changedByte(headerSize + 12)},
		{name: "changed tag", data: changedByte(len(message) - 1)},
		{name: "trailing data", data: append(bytes.Clone(message), 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			plaintext, err := cryptoutil.Decrypt(tt.data, key)
			if err == nil || plaintext != nil {
				t.Fatal("damaged message returned plaintext or no error")
			}
		})
	}
}

func TestDecryptRejectsWrongKey(t *testing.T) {
	key := generateRSAKey(t)
	otherKey := generateRSAKey(t)
	message, err := cryptoutil.Encrypt([]byte("metrics"), &key.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if plaintext, err := cryptoutil.Decrypt(message, otherKey); err == nil || plaintext != nil {
		t.Fatal("wrong RSA key returned plaintext or no error")
	}
}

func TestCryptoRejectsMissingKeys(t *testing.T) {
	for _, key := range []*rsa.PublicKey{nil, {}} {
		if message, err := cryptoutil.Encrypt([]byte("metrics"), key); err == nil || message != nil {
			t.Fatal("missing public key returned a message or no error")
		}
	}
	for _, key := range []*rsa.PrivateKey{nil, {}} {
		if plaintext, err := cryptoutil.Decrypt([]byte("metrics"), key); err == nil || plaintext != nil {
			t.Fatal("missing private key returned plaintext or no error")
		}
	}
}

func TestCryptoConcurrentCalls(t *testing.T) {
	key := generateRSAKey(t)
	for i := range 8 {
		t.Run(strconv.Itoa(i), func(t *testing.T) {
			t.Parallel()
			data := bytes.Repeat([]byte{byte(i)}, 1000+i)
			message, err := cryptoutil.Encrypt(data, &key.PublicKey)
			if err != nil {
				t.Fatal(err)
			}
			plaintext, err := cryptoutil.Decrypt(message, key)
			if err != nil || !bytes.Equal(plaintext, data) {
				t.Fatalf("concurrent decryption failed: %v", err)
			}
		})
	}
}

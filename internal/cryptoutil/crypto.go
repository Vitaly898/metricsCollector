package cryptoutil

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"errors"
	"fmt"
)

const (
	messageVersion byte = 1
	aesKeySize          = 32
	oaepLabel           = "metricsCollector/encryption/v1"
)

// Encrypt шифрует data новым случайным ключом AES-256-GCM, а ключ AES —
// публичным RSA-ключом через OAEP-SHA256. publicKey должен быть корректным RSA-ключом.
// Метка OAEP — "metricsCollector/encryption/v1".
// Формат результата: версия (1 байт), зашифрованный ключ AES (publicKey.Size() байт),
// nonce (12 байт), шифротекст и тег GCM (16 байт). Версия и ключ входят в GCM AAD.
func Encrypt(data []byte, publicKey *rsa.PublicKey) ([]byte, error) {
	if publicKey == nil || publicKey.N == nil {
		return nil, errors.New("missing RSA public key")
	}
	key := make([]byte, aesKeySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("generate AES key: %w", err)
	}
	encryptedKey, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, publicKey, key, []byte(oaepLabel))
	if err != nil {
		return nil, fmt.Errorf("encrypt AES key: %w", err)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}

	headerSize := 1 + len(encryptedKey)
	message := make([]byte, headerSize, headerSize+len(data)+gcm.Overhead())
	message[0] = messageVersion
	copy(message[1:], encryptedKey)
	return gcm.Seal(message, nil, data, message), nil
}

// Decrypt расшифровывает сообщение Encrypt приватным RSA-ключом.
// privateKey должен быть корректным RSA-ключом. Повреждение сообщения,
// неподдерживаемая версия или чужой ключ возвращают ошибку без открытых данных.
func Decrypt(data []byte, privateKey *rsa.PrivateKey) ([]byte, error) {
	if privateKey == nil || privateKey.N == nil {
		return nil, errors.New("missing RSA private key")
	}
	if len(data) == 0 || data[0] != messageVersion {
		return nil, errors.New("unsupported encrypted message version")
	}
	headerSize := 1 + privateKey.Size()
	if len(data) < headerSize {
		return nil, errors.New("truncated encrypted message header")
	}
	key, err := rsa.DecryptOAEP(sha256.New(), nil, privateKey, data[1:headerSize], []byte(oaepLabel))
	if err != nil {
		return nil, fmt.Errorf("decrypt AES key: %w", err)
	}
	if len(key) != aesKeySize {
		return nil, errors.New("invalid AES-256 key length")
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	plaintext, err := gcm.Open(nil, nil, data[headerSize:], data[:headerSize])
	if err != nil {
		return nil, fmt.Errorf("decrypt message: %w", err)
	}
	return plaintext, nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("create AES cipher: %w", err)
	}
	gcm, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, fmt.Errorf("create AES-GCM: %w", err)
	}
	return gcm, nil
}

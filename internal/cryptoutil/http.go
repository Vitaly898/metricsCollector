package cryptoutil

// EncryptionHeader обозначает шифрование тела HTTP-запроса поверх Content-Encoding.
const EncryptionHeader = "X-Content-Encryption"

// EncryptionAlgorithm задаёт значение EncryptionHeader для формата Encrypt.
const EncryptionAlgorithm = "RSA-OAEP-SHA256-AES-256-GCM"

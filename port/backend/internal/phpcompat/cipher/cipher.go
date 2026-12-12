// Package cipher is Mautic's EncryptionHelper with OpenSSLCipher, the only
// cipher that app/bundles/CoreBundle/Config/services.php wires. Mautic uses
// it for plugin_integration_settings.api_keys values and S/MIME key files.
//
// Stored format (EncryptionHelper::encrypt):
//
//	base64(openssl_b64) + "|" + base64(iv)
//
// where openssl_b64 = base64(AES-256-CBC-PKCS7(msg + hmac, key, iv)),
// msg = serialize($data), hmac = hex(HMAC-SHA256(msg, last 32 hex chars of
// the key)), and key = pack('H*', mautic.secret_key) cut or zero-padded to
// 32 bytes. The ciphertext is base64-encoded twice.
package cipher

import (
	"bytes"
	"crypto/aes"
	stdcipher "crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"mauticgo/internal/phpcompat/internal/phpfn"
	"mauticgo/internal/phpcompat/serialize"
)

// IVSize is openssl_cipher_iv_length('AES-256-CBC').
const IVSize = 16

// ErrDecrypt means PHP EncryptionHelper::decrypt() returns false, or
// OpenSSLCipher::decrypt() throws InvalidDecryptionException: the IV is not
// 16 bytes, the data does not decrypt, or the HMAC does not match.
var ErrDecrypt = errors.New("cipher: decryption failed")

// GenerateKey returns a new mautic.secret_key: 64 lowercase hex characters,
// the same format as EncryptionHelper::generateKey() (sha256 hex). It uses
// crypto/rand instead of PHP's hash('sha256', uniqid(mt_rand(), true)).
func GenerateKey() (string, error) {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(b[:]), nil
}

// Encrypt is EncryptionHelper::encrypt($data) with a random IV.
// secretKey is the mautic.secret_key parameter, as is.
func Encrypt(secretKey string, data serialize.Value) (string, error) {
	iv := make([]byte, IVSize)
	if _, err := rand.Read(iv); err != nil {
		return "", err
	}
	return EncryptWithIV(secretKey, data, iv)
}

// EncryptWithIV is Encrypt with a given IV. Use it only for tests: a fixed
// IV leaks equal plaintexts.
func EncryptWithIV(secretKey string, data serialize.Value, iv []byte) (string, error) {
	msg, err := serialize.Marshal(data)
	if err != nil {
		return "", err
	}
	enc, err := OpenSSLEncrypt(msg, secretKey, iv)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString([]byte(enc)) + "|" + base64.StdEncoding.EncodeToString(iv), nil
}

// Decrypt is EncryptionHelper::decrypt($data).
//
// It returns an error wrapping ErrDecrypt where PHP returns false. When the
// data decrypts but the plaintext fails Serializer::decode (PHP throws), the
// error is the one from serialize.SerializerDecode. Note that PHP also gives
// false for the valid plaintext "b:0;"; Go gives Bool(false) and no error.
//
// Both base64 layers are decoded the lenient PHP way. A value with no "|"
// gives ErrDecrypt (PHP: a warning, then false). Parts after a second "|"
// are ignored, as PHP does.
func Decrypt(secretKey, data string) (serialize.Value, error) {
	encPart, ivPart, found := strings.Cut(data, "|")
	if !found {
		return nil, fmt.Errorf("%w: no '|' separator", ErrDecrypt)
	}
	ivPart, _, _ = strings.Cut(ivPart, "|")
	enc := phpfn.Base64Decode([]byte(encPart))
	iv := phpfn.Base64Decode([]byte(ivPart))
	msg, err := OpenSSLDecrypt(enc, secretKey, iv)
	if err != nil {
		return nil, err
	}
	return serialize.SerializerDecode(msg)
}

// key is pack('H*', $key) as OpenSSL uses it for AES-256: cut to 32 bytes or
// padded with zero bytes. packed is the full pack() result for the HMAC key.
func key(secretKey string) (aesKey, hmacKey []byte) {
	// PHP warns for a non-hex digit and uses 0; Mautic keys are always hex.
	packed, _ := phpfn.PackHex(secretKey)
	aesKey = make([]byte, 32)
	copy(aesKey, packed)
	hexKey := hex.EncodeToString(packed)
	if len(hexKey) > 32 {
		hexKey = hexKey[len(hexKey)-32:]
	}
	return aesKey, []byte(hexKey)
}

func mac(msg, hmacKey []byte) []byte {
	h := hmac.New(sha256.New, hmacKey)
	h.Write(msg)
	return []byte(hex.EncodeToString(h.Sum(nil)))
}

// OpenSSLEncrypt is OpenSSLCipher::encrypt($msg, $key, $iv): the base64 text
// that openssl_encrypt(..., options 0) returns. iv must be 16 bytes (PHP
// pads or cuts another length with a warning; Mautic never does that).
func OpenSSLEncrypt(msg []byte, secretKey string, iv []byte) (string, error) {
	if len(iv) != IVSize {
		return "", fmt.Errorf("cipher: IV must be %d bytes, got %d", IVSize, len(iv))
	}
	aesKey, hmacKey := key(secretKey)
	plain := append(append(make([]byte, 0, len(msg)+64+aes.BlockSize), msg...), mac(msg, hmacKey)...)
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	plain = append(plain, bytes.Repeat([]byte{byte(pad)}, pad)...)
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return "", err
	}
	stdcipher.NewCBCEncrypter(block, iv).CryptBlocks(plain, plain)
	return base64.StdEncoding.EncodeToString(plain), nil
}

// OpenSSLDecrypt is OpenSSLCipher::decrypt($enc, $key, $iv), where enc is
// the base64 text from OpenSSLEncrypt (decoded the lenient PHP way).
//
// Like PHP, it applies trim() to the plaintext before it splits off the
// 64-character HMAC. So a message that starts with " \t\n\r\0\x0B" fails,
// and a message shorter than the HMAC is compared as a whole. Every
// failure wraps ErrDecrypt.
func OpenSSLDecrypt(enc []byte, secretKey string, iv []byte) ([]byte, error) {
	if len(iv) != IVSize {
		return nil, fmt.Errorf("%w: IV is %d bytes", ErrDecrypt, len(iv))
	}
	aesKey, hmacKey := key(secretKey)
	// openssl_decrypt() returns false, which trim() turns into "".
	plain := phpfn.Trim(aesDecrypt(phpfn.Base64Decode(enc), aesKey, iv))
	split := max(len(plain)-64, 0)
	msg, hash := plain[:split], plain[split:]
	if subtle.ConstantTimeCompare(hash, mac(msg, hmacKey)) != 1 {
		return nil, fmt.Errorf("%w: HMAC mismatch", ErrDecrypt)
	}
	return msg, nil
}

// aesDecrypt returns nil where openssl_decrypt() returns false.
func aesDecrypt(data, aesKey, iv []byte) []byte {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil
	}
	block, err := aes.NewCipher(aesKey)
	if err != nil {
		return nil
	}
	out := make([]byte, len(data))
	stdcipher.NewCBCDecrypter(block, iv).CryptBlocks(out, data)
	// EVP_DecryptFinal checks PKCS#7 padding.
	pad := int(out[len(out)-1])
	if pad == 0 || pad > aes.BlockSize {
		return nil
	}
	for _, c := range out[len(out)-pad:] {
		if int(c) != pad {
			return nil
		}
	}
	return out[:len(out)-pad]
}

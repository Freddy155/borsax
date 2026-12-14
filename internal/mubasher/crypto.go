package mubasher

import (
	"crypto/md5"
	"crypto/sha512"
	"encoding/hex"
	"math/rand"

	"golang.org/x/crypto/pbkdf2"
)

func MD5Hex(value string) string {
	if value == "" {
		return ""
	}
	sum := md5.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

func PBKDF2Hex(value string) string {
	if value == "" {
		return ""
	}
	sum := pbkdf2.Key([]byte(value), []byte("MUBASHER"), 10000, 64, sha512.New)
	return hex.EncodeToString(sum)
}

func PhoenixEncrypt(data string) string {
	if data == "" {
		return data
	}
	raw := []byte(data)
	if raw[0] == 25 {
		return data
	}
	b2 := byte(rand.Intn(96) + 32)
	for b2 == 61 {
		b2 = byte(rand.Intn(96) + 32)
	}
	return phoenixEncryptWith(data, b2)
}

func phoenixEncryptWith(data string, b2 byte) string {
	escaped := unicodeEscape(data)
	out := make([]byte, len(escaped)+2)
	out[0] = 25
	out[1] = b2
	for i, b := range []byte(escaped) {
		num := int(b) + 24 + int(b2)
		if num > 126 {
			num -= 86
		}
		out[i+2] = byte(num)
	}
	return string(out)
}

func unicodeEscape(s string) string {
	var b []byte
	for _, r := range s {
		b = append(b, '\\', 'u')
		b = append(b, hexByte(byte(r>>8))...)
		b = append(b, hexByte(byte(r))...)
	}
	return string(b)
}

func hexByte(v byte) []byte {
	const digits = "0123456789abcdef"
	return []byte{digits[v>>4], digits[v&0x0f]}
}

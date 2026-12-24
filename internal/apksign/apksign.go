// Package apksign подписывает APK по схеме v2 (Android 7+), чтобы для выпуска не нужны были Java и Android SDK.
// Формат: https://source.android.com/docs/security/features/apksigning/v2
package apksign

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"errors"
)

const (
	magic     = "APK Sig Block 42"
	schemeV2  = 0x7109871a
	ecdsaP256 = 0x0201 // ECDSA с SHA2-256
	chunkSize = 1 << 20
)

// Sign возвращает APK с новой подписью. Прежняя подпись (Flutter ставит отладочную) убирается.
func Sign(apk []byte, key *ecdsa.PrivateKey, cert []byte) ([]byte, error) {
	if key.Curve.Params().BitSize != 256 {
		return nil, errors.New("нужен ключ P-256")
	}
	entries, directory, end, err := split(apk)
	if err != nil {
		return nil, err
	}
	pub, err := x509.MarshalPKIXPublicKey(&key.PublicKey)
	if err != nil {
		return nil, err
	}
	// Для подсчёта хеша каталог считается стоящим на месте блока подписи.
	end = bytes.Clone(end)
	binary.LittleEndian.PutUint32(end[16:], uint32(len(entries)))
	sum := digest(entries, directory, end)
	signed := join(
		prefixed(prefixed(join(u32(ecdsaP256), prefixed(sum)))), // хеши
		prefixed(prefixed(cert)),                                // сертификаты
		prefixed(nil),                                           // дополнительные поля
	)
	h := sha256.Sum256(signed)
	sig, err := ecdsa.SignASN1(rand.Reader, key, h[:])
	if err != nil {
		return nil, err
	}
	signer := join(prefixed(signed), prefixed(prefixed(join(u32(ecdsaP256), prefixed(sig)))), prefixed(pub))
	value := prefixed(prefixed(signer))

	pair := join(u64(uint64(len(value)+4)), u32(schemeV2), value)
	size := u64(uint64(len(pair) + 8 + len(magic)))
	block := join(size, pair, size, []byte(magic))
	binary.LittleEndian.PutUint32(end[16:], uint32(len(entries)+len(block)))
	return join(entries, block, directory, end), nil
}

// split делит APK на файлы, каталог и концевую запись, пропуская прежний блок подписи.
func split(apk []byte) (entries, directory, end []byte, err error) {
	bad := errors.New("это не APK")
	at := -1
	for i := len(apk) - 22; i >= 0 && i >= len(apk)-22-65535; i-- {
		if binary.LittleEndian.Uint32(apk[i:]) == 0x06054b50 && i+22+int(binary.LittleEndian.Uint16(apk[i+20:])) == len(apk) {
			at = i
			break
		}
	}
	if at < 0 {
		return nil, nil, nil, bad
	}
	end = apk[at:]
	size, start := uint64(binary.LittleEndian.Uint32(end[12:])), uint64(binary.LittleEndian.Uint32(end[16:]))
	if start+size != uint64(at) {
		return nil, nil, nil, bad
	}
	directory, entries = apk[start:at], apk[:start]
	if n := len(entries); n >= 32 && string(entries[n-16:]) == magic {
		block := binary.LittleEndian.Uint64(entries[n-24:])
		if block > uint64(n-8) || block < 24 {
			return nil, nil, nil, bad
		}
		entries = entries[:uint64(n)-block-8]
	}
	return entries, directory, end, nil
}

// digest — хеш от хешей кусков по мегабайту.
func digest(sections ...[]byte) []byte {
	var sums []byte
	count := uint32(0)
	for _, s := range sections {
		for len(s) > 0 {
			part := s[:min(chunkSize, len(s))]
			s = s[len(part):]
			h := sha256.New()
			h.Write(append([]byte{0xa5}, u32(uint32(len(part)))...))
			h.Write(part)
			sums = h.Sum(sums)
			count++
		}
	}
	h := sha256.Sum256(join([]byte{0x5a}, u32(count), sums))
	return h[:]
}

func u32(v uint32) []byte         { return binary.LittleEndian.AppendUint32(nil, v) }
func u64(v uint64) []byte         { return binary.LittleEndian.AppendUint64(nil, v) }
func join(parts ...[]byte) []byte { return bytes.Join(parts, nil) }
func prefixed(b []byte) []byte    { return join(u32(uint32(len(b))), b) }

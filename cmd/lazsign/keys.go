package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"laz/internal/apksign"
)

func signAPK(keyPath, from, to string) error {
	key, cert, err := androidKey(keyPath)
	if err != nil {
		return err
	}
	in, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	out, err := apksign.Sign(in, key, cert)
	if err != nil {
		return err
	}
	return os.WriteFile(to, out, 0o644)
}

// androidKey читает ключ и сертификат. Android ставит обновление, только если они те же, что у прошлой версии.
func androidKey(path string) (*ecdsa.PrivateKey, []byte, error) {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		if err := createAndroidKey(path); err != nil {
			return nil, nil, err
		}
	}
	b, err := readKey(path)
	if err != nil {
		return nil, nil, err
	}
	bad := errors.New("файл ключа Android повреждён")
	first, rest := pem.Decode(b)
	second, _ := pem.Decode(rest)
	if first == nil || second == nil {
		return nil, nil, bad
	}
	parsed, err := x509.ParsePKCS8PrivateKey(first.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok {
		return nil, nil, bad
	}
	return key, second.Bytes, nil
}

func createAndroidKey(path string) error {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	t := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Laz"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().AddDate(50, 0, 0)}
	cert, err := x509.CreateCertificate(rand.Reader, t, t, &key.PublicKey, key)
	if err != nil {
		return err
	}
	der, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	return writeKey(path, append(pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der}),
		pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert})...))
}

func readKey(path string) ([]byte, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("ключ %s доступен другим пользователям, нужны права 0600", path)
	}
	return os.ReadFile(path)
}

// writeKey создаёт файл ключа и никогда не заменяет существующий.
func writeKey(path string, b []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	return errors.Join(err, f.Close())
}

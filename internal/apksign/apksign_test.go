package apksign

import (
	"archive/zip"
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"io"
	"testing"
)

// Совместимость с Android проверяет apksigner на сервере сборки, здесь — целость самого архива.
func TestSignKeepsArchive(t *testing.T) {
	var b bytes.Buffer
	w := zip.NewWriter(&b)
	f, _ := w.CreateHeader(&zip.FileHeader{Name: "lib/a.so", Method: zip.Store})
	_, _ = f.Write(bytes.Repeat([]byte("x"), 3<<20))
	_ = w.Close()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	one, err := Sign(b.Bytes(), key, []byte("сертификат"))
	if err != nil {
		t.Fatal(err)
	}
	two, err := Sign(one, key, []byte("сертификат"))
	if err != nil {
		t.Fatal(err)
	}
	if n := bytes.Count(two, []byte(magic)); n != 1 {
		t.Errorf("блоков подписи %d, нужен один", n)
	}
	r, err := zip.NewReader(bytes.NewReader(two), int64(len(two)))
	if err != nil {
		t.Fatal(err)
	}
	in, err := r.File[0].Open()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := io.ReadAll(in); err != nil || len(got) != 3<<20 {
		t.Error(len(got), err)
	}
	for _, bad := range [][]byte{nil, []byte("PK"), bytes.Repeat([]byte{0}, 100), two[:len(two)-1]} {
		if _, err := Sign(bad, key, nil); err == nil {
			t.Error("принят испорченный файл")
		}
	}
}

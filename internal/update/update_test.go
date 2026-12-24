package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"testing"
)

func TestCheck(t *testing.T) {
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	dir, k := t.TempDir(), base64.StdEncoding.EncodeToString(pub)
	for _, name := range filesFor("windows/amd64") {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(name), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sign(key, dir, "1.2.3", "windows/amd64"); err != nil {
		t.Fatal(err)
	}
	if err := Check(k, dir, "1.2.3", "windows/amd64"); err != nil {
		t.Error(err)
	}
	if Check(k, dir, "1.2.4", "windows/amd64") == nil || Check(k, dir, "1.2.3", "linux/amd64") == nil {
		t.Error("принята чужая версия или система")
	}
	_ = os.WriteFile(filepath.Join(dir, "laz.exe"), []byte("другое"), 0o600)
	if Check(k, dir, "1.2.3", "windows/amd64") == nil {
		t.Error("принят подменённый файл")
	}
}

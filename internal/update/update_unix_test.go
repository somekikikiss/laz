//go:build !windows

package update

import (
	"crypto/ed25519"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

// build создаёт сборку, где laz — скрипт, который печатает версию.
func build(t *testing.T, key ed25519.PrivateKey, version, prints string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range Files {
		body := name + " " + version
		if name == "laz" {
			body = "#!/bin/sh\necho " + prints + "\n"
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := Sign(key, dir, version, Platform); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestInstall(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, stranger, _ := ed25519.GenerateKey(nil)
	write := func(dir, name, body string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	cases := map[string]struct {
		src  func() string
		want string
	}{
		"верная":        {func() string { return build(t, key, "0.10.0", "0.10.0") }, ""},
		"чужая подпись": {func() string { return build(t, stranger, "0.10.0", "0.10.0") }, "подпись"},
		"старая версия": {func() string { return build(t, key, "0.8.9", "0.8.9") }, "не новее"},
		"та же версия":  {func() string { return build(t, key, "0.9.0", "0.9.0") }, "не новее"},
		"подменён файл": {func() string { d := build(t, key, "0.10.0", "0.10.0"); write(d, "xray", "зло"); return d }, "xray"},
		"подменён список": {func() string {
			d := build(t, key, "0.10.0", "0.10.0")
			write(d, manifestName, `{"version":"9.0.0"}`)
			return d
		}, "подпись"},
		"не запускается":  {func() string { return build(t, key, "0.10.0", "другое") }, "не запускается"},
		"нет такой папки": {func() string { return "/nonexistent" }, "нет файла"},
		"канал, не файл": {func() string {
			d := build(t, key, "0.10.0", "0.10.0")
			_ = os.Remove(filepath.Join(d, "xray"))
			if err := syscall.Mkfifo(filepath.Join(d, "xray"), 0o644); err != nil {
				t.Fatal(err)
			}
			return d
		}, "не обычный файл"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for _, f := range Files {
				write(dir, f, "старый")
			}
			u := &Updater{Dir: dir, Version: "0.9.0", Key: base64.StdEncoding.EncodeToString(pub)}
			err := u.Install(c.src())
			if (c.want == "") != (err == nil) || err != nil && !strings.Contains(err.Error(), c.want) {
				t.Fatal(err)
			}
			left, _ := os.ReadDir(dir)
			if len(left) != len(Files) {
				t.Error("остались временные файлы")
			}
			for _, f := range Files {
				b, _ := os.ReadFile(filepath.Join(dir, f))
				if old := string(b) == "старый"; old != (c.want != "") {
					t.Errorf("%s: старый=%v", f, old)
				}
			}
			if c.want == "" {
				if st, _ := os.Stat(filepath.Join(dir, "laz")); st.Mode().Perm() != 0o755 {
					t.Error(st.Mode())
				}
			}
		})
	}
	if err := (&Updater{Dir: t.TempDir(), Version: "0.9.0"}).Install("/"); err == nil {
		t.Error("без ключа обновляться нельзя")
	}
}

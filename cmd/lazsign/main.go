// lazsign подписывает сборку, чтобы служба могла обновиться без пароля.
//
//	lazsign pub КЛЮЧ                  открытый ключ; если файла ключа нет, создаёт его
//	lazsign sign КЛЮЧ ПАПКА ВЕРСИЯ [СИСТЕМА]   подписать сборку
//	lazsign check ОТКРЫТЫЙ_КЛЮЧ ПАПКА ВЕРСИЯ СИСТЕМА   сверить сборку с подписью
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"laz/internal/update"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	switch {
	case len(args) == 2 && args[0] == "pub":
		key, err := load(args[1])
		if errors.Is(err, os.ErrNotExist) {
			key, err = create(args[1])
		}
		if err != nil {
			return err
		}
		fmt.Println(base64.StdEncoding.EncodeToString(key.Public().(ed25519.PublicKey)))
		return nil
	case (len(args) == 4 || len(args) == 5) && args[0] == "sign":
		key, err := load(args[1])
		if err != nil {
			return err
		}
		platform := update.Platform
		if len(args) == 5 {
			platform = args[4]
		}
		return update.Sign(key, args[2], args[3], platform)
	case len(args) == 5 && args[0] == "check":
		return update.Check(args[1], args[2], args[3], args[4])
	}
	return errors.New("нужно: lazsign pub КЛЮЧ или lazsign sign КЛЮЧ ПАПКА ВЕРСИЯ [windows/amd64]")
}

func load(path string) (ed25519.PrivateKey, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if runtime.GOOS != "windows" && st.Mode().Perm()&0o077 != 0 {
		return nil, fmt.Errorf("ключ %s доступен другим пользователям, нужны права 0600", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	seed, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(seed) != ed25519.SeedSize {
		return nil, errors.New("файл ключа повреждён")
	}
	return ed25519.NewKeyFromSeed(seed), nil
}

func create(path string) (ed25519.PrivateKey, error) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, err
	}
	_, err = f.WriteString(base64.StdEncoding.EncodeToString(key.Seed()) + "\n")
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return key, err
}

// Package update обновляет службу без пароля администратора. Служба работает от root, поэтому
// принимает только файлы с верной подписью сборки и только более новой версии.
package update

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	manifestName  = "manifest.json"
	signatureName = "manifest.sig"
	signContext   = "laz-update-v1\n" // подпись нельзя выдать за подпись чего-то другого
)

// Platform — система, для которой собрана служба.
const Platform = runtime.GOOS + "/" + runtime.GOARCH

// Files — всё, из чего состоит служба этой системы.
var Files = filesFor(Platform)

// filesFor возвращает файлы службы. laz последний: он заменяется, когда остальное уже на месте.
func filesFor(platform string) []string {
	if strings.HasPrefix(platform, "windows/") {
		return []string{"xray.exe", "wintun.dll", "geoip.dat", "geosite.dat", "laz.exe"}
	}
	return []string{"xray", "geoip.dat", "geosite.dat", "laz"}
}

var mainFile = Files[len(Files)-1]

type Manifest struct {
	Version  string            `json:"version"`
	Platform string            `json:"platform"`
	SHA256   map[string]string `json:"sha256"`
}

// Sign подписывает файлы сборки в папке dir для указанной системы.
func Sign(key ed25519.PrivateKey, dir, version, platform string) error {
	m := Manifest{Version: version, Platform: platform, SHA256: map[string]string{}}
	for _, name := range filesFor(platform) {
		sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		m.SHA256[name] = sum
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, manifestName), b, 0o644); err != nil {
		return err
	}
	sig := base64.StdEncoding.EncodeToString(ed25519.Sign(key, append([]byte(signContext), b...)))
	return os.WriteFile(filepath.Join(dir, signatureName), []byte(sig), 0o644)
}

// Check сверяет папку dir с её подписанным описанием, как это потом сделает служба.
func Check(key, dir, version, platform string) error {
	m, err := readManifest(key, dir)
	if err != nil {
		return err
	}
	if m.Version != version || m.Platform != platform {
		return fmt.Errorf("подписана сборка %s для %s, а нужна %s для %s", m.Version, m.Platform, version, platform)
	}
	for _, name := range filesFor(platform) {
		sum, err := hashFile(filepath.Join(dir, name))
		if err != nil {
			return err
		}
		if sum != m.SHA256[name] {
			return fmt.Errorf("файл %s не совпадает с подписанным", name)
		}
	}
	return nil
}

func hashFile(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// readManifest читает описание сборки и проверяет его подпись.
func readManifest(pub, dir string) (m Manifest, err error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(pub))
	if err != nil || len(key) != ed25519.PublicKeySize {
		return m, errors.New("служба собрана без ключа, обновить её можно только с паролем")
	}
	b, err := readSmall(filepath.Join(dir, manifestName))
	if err != nil {
		return m, err
	}
	s, err := readSmall(filepath.Join(dir, signatureName))
	if err != nil {
		return m, err
	}
	sig, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(s)))
	if err != nil || !ed25519.Verify(key, append([]byte(signContext), b...), sig) {
		return m, errors.New("подпись обновления не подходит")
	}
	if json.Unmarshal(b, &m) != nil {
		return m, errors.New("описание обновления повреждено")
	}
	return m, nil
}

type Updater struct {
	Dir     string // папка службы, писать в неё может только root
	Version string // версия работающей службы
	Key     string // открытый ключ сборки, base64
	mu      sync.Mutex
}

// Install проверяет сборку в папке src и ставит её. После успеха службу нужно перезапустить.
func (u *Updater) Install(src string) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if v := filepath.VolumeName(src); len(v) > 2 || !filepath.IsAbs(src) {
		return errors.New("нужна папка на этом компьютере") // служба не должна ходить на чужие серверы
	}
	m, err := readManifest(u.Key, src)
	if err != nil {
		return err
	}
	if m.Platform != Platform {
		return fmt.Errorf("сборка для другой системы (%s)", m.Platform)
	}
	// Иначе старой подписанной сборкой можно было бы вернуть уже исправленную ошибку.
	if newer, err := Newer(m.Version, u.Version); err != nil {
		return err
	} else if !newer {
		return fmt.Errorf("версия %s не новее установленной %s", m.Version, u.Version)
	}
	defer func() {
		for _, name := range Files {
			_ = os.Remove(u.temp(name))
		}
	}()
	// Сначала копируем к себе и сверяем именно копию: исходный файл пользователь мог подменить после проверки.
	for _, name := range Files {
		sum, err := copyFile(filepath.Join(src, name), u.temp(name), name == mainFile || strings.HasPrefix(name, "xray"))
		if err != nil {
			return err
		}
		if want := m.SHA256[name]; want == "" || sum != want {
			return fmt.Errorf("файл %s не совпадает с подписанным", name)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, u.temp(mainFile), "version").Output()
	if err != nil || strings.TrimSpace(string(out)) != m.Version {
		return errors.New("новая служба не запускается, оставлена прежняя")
	}
	for _, name := range Files {
		if err := replace(u.temp(name), filepath.Join(u.Dir, name)); err != nil {
			return err
		}
	}
	return nil
}

func (u *Updater) temp(name string) string { return filepath.Join(u.Dir, ".new-"+name) }

// open не зависнет на канале и не примет устройство вместо файла.
func open(path string) (*os.File, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, fmt.Errorf("в сборке нет файла %s", filepath.Base(path))
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		_ = f.Close()
		return nil, fmt.Errorf("%s — не обычный файл", filepath.Base(path))
	}
	return f, nil
}

func readSmall(path string) ([]byte, error) {
	f, err := open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, 64<<10))
}

func copyFile(src, dst string, executable bool) (sum string, err error) {
	in, err := open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	_ = os.Remove(dst) // мог остаться после прерванного обновления
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(out, h), io.LimitReader(in, 256<<20))
	mode := os.FileMode(0o644)
	if executable {
		mode = 0o755
	}
	if err == nil {
		err = out.Chmod(mode)
	}
	if err == nil {
		err = out.Sync()
	}
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	return hex.EncodeToString(h.Sum(nil)), err
}

// Newer сравнивает версии вида 1.2.3.
func Newer(a, b string) (bool, error) {
	x, err := parse(a)
	if err != nil {
		return false, err
	}
	y, err := parse(b)
	if err != nil {
		return false, err
	}
	for i := range x {
		if x[i] != y[i] {
			return x[i] > y[i], nil
		}
	}
	return false, nil
}

func parse(v string) (out [3]uint64, err error) {
	parts := strings.Split(v, ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("непонятная версия %q", v)
	}
	for i, p := range parts {
		if out[i], err = strconv.ParseUint(p, 10, 32); err != nil {
			return out, fmt.Errorf("непонятная версия %q", v)
		}
	}
	return out, nil
}

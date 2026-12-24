package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"laz/internal/xray"
)

const geoPeriod = 7 * 24 * time.Hour

// StartGeoUpdate обновляет списки в фоне. Ход виден в снимке состояния.
func (e *Engine) StartGeoUpdate(ctx context.Context) error {
	if e.cfg.GeoDir == "" || e.cfg.GeoURL == "" {
		return errors.New("обновление списков не настроено")
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.geoBusy {
		return errors.New("списки уже обновляются")
	}
	e.geoBusy, e.geoTried = true, time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		changed, err := e.updateGeo(ctx)
		e.mu.Lock()
		e.geoBusy = false
		e.state.GeoError = ""
		if err != nil {
			e.state.GeoError = err.Error()
		} else {
			e.state.GeoCheckedAt = time.Now()
		}
		_ = e.saveLocked()
		e.mu.Unlock()
		switch {
		case err != nil:
			e.logf("списки не обновились: " + err.Error())
		case changed:
			// Связь не рвём: новые списки подхватятся при следующем подключении.
			e.logf("списки сайтов обновлены, заработают со следующего подключения")
		}
	}()
	return nil
}

// AutoGeoUpdate обновляет списки раз в неделю, а после ошибки повторяет через шесть часов.
func (e *Engine) AutoGeoUpdate(ctx context.Context) {
	e.mu.Lock()
	due := e.state.Settings.GeoAuto && e.phase == On && !e.geoBusy &&
		time.Since(e.state.GeoCheckedAt) > geoPeriod && time.Since(e.geoTried) > 6*time.Hour
	e.mu.Unlock()
	if due {
		_ = e.StartGeoUpdate(ctx)
	}
}

func (e *Engine) updateGeo(ctx context.Context) (changed bool, err error) {
	if err := os.MkdirAll(e.cfg.GeoDir, 0o755); err != nil {
		return false, err
	}
	tmp, err := os.MkdirTemp(e.cfg.GeoDir, "new-")
	if err != nil {
		return false, err
	}
	defer func() {
		for _, f := range geoFiles {
			_ = os.Remove(filepath.Join(tmp, f))
		}
		_ = os.Remove(tmp)
	}()
	current := e.assets()
	for _, f := range geoFiles {
		sum, err := e.geoSum(ctx, f)
		if err != nil {
			return false, err
		}
		dst, have := filepath.Join(tmp, f), filepath.Join(current, f)
		if s, err := fileSum(have); err == nil && s == sum {
			if err := copyFile(have, dst); err != nil {
				return false, err
			}
			continue
		}
		changed = true
		if err := e.geoGet(ctx, f, dst); err != nil {
			return false, err
		}
		if s, err := fileSum(dst); err != nil || s != sum {
			return false, fmt.Errorf("%s скачался с ошибкой, контрольная сумма не совпала", f)
		}
	}
	if !changed {
		return false, nil
	}
	// Новые списки должны подойти к правилам пользователя, иначе Xray не запустится.
	e.mu.Lock()
	rules := slices.Clone(e.state.Rules)
	e.mu.Unlock()
	conf, err := xray.RulesCheck(rules)
	if err != nil {
		return false, err
	}
	r := e.cfg.Runner
	r.Assets = tmp
	if err := r.Test(conf); err != nil {
		return false, fmt.Errorf("новые списки не подошли, оставлены прежние: %w", err)
	}
	for _, f := range geoFiles {
		if err := os.Rename(filepath.Join(tmp, f), filepath.Join(e.cfg.GeoDir, f)); err != nil {
			return false, err
		}
	}
	return true, nil
}

func (e *Engine) geoSum(ctx context.Context, file string) (string, error) {
	var b strings.Builder
	if err := download(ctx, e.cfg.GeoURL+file+".sha256sum", &b, 1<<10); err != nil {
		return "", err
	}
	f := strings.Fields(b.String())
	if len(f) == 0 || len(f[0]) != 64 {
		return "", errors.New("непонятная контрольная сумма списков")
	}
	return strings.ToLower(f[0]), nil
}

func (e *Engine) geoGet(ctx context.Context, file, dst string) error {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	err = download(ctx, e.cfg.GeoURL+file, f, 100<<20)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func download(ctx context.Context, raw string, w io.Writer, limit int64) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "Laz")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return fmt.Errorf("списки не скачались: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("списки не скачались: HTTP %d", resp.StatusCode)
	}
	n, err := io.Copy(w, io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return fmt.Errorf("списки скачались не полностью: %w", err)
	}
	if n > limit {
		return errors.New("файл списков слишком большой")
	}
	return nil
}

func fileSum(path string) (string, error) {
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

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}

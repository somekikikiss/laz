package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"laz/internal/link"
	"laz/internal/model"
	"laz/internal/xray"
)

// AddLinks добавляет серверы из вставленного текста.
func (e *Engine) AddLinks(text string) (added, skipped int, err error) {
	links, skipped, err := link.ParseList(text)
	if err != nil {
		return 0, skipped, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if len(e.state.Servers)+len(links) > 2000 {
		return 0, skipped, errors.New("слишком много серверов")
	}
	for _, l := range links {
		if slices.ContainsFunc(e.state.Servers, func(s model.Server) bool { return s.Link == l }) {
			continue
		}
		e.state.Servers = append(e.state.Servers, model.Server{ID: model.NewID(), Link: l})
		added++
	}
	return added, skipped, e.saveLocked()
}

func (e *Engine) RemoveServer(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.serverLocked(id)
	if s == nil {
		return errors.New("сервер не найден")
	}
	if s.SubID != "" {
		return errors.New("сервер пришёл из подписки, удалите подписку")
	}
	if e.phase != Off && e.current == id {
		return errors.New("сервер сейчас используется, сначала отключитесь")
	}
	e.state.Servers = slices.DeleteFunc(e.state.Servers, func(s model.Server) bool { return s.ID == id })
	delete(e.delays, id)
	return e.saveLocked()
}

func subHost(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return u.Hostname()
}

func (e *Engine) AddSubscription(ctx context.Context, raw, name string) error {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return errors.New("нужна ссылка, которая начинается с https://")
	}
	if name = strings.TrimSpace(name); name == "" {
		name = u.Hostname()
	}
	e.mu.Lock()
	dup := slices.ContainsFunc(e.state.Subscriptions, func(s model.Subscription) bool { return s.URL == raw })
	tooMany := len(e.state.Subscriptions) >= 20
	e.mu.Unlock()
	if tooMany {
		return errors.New("слишком много подписок")
	}
	if dup {
		return errors.New("такая подписка уже есть")
	}
	links, skipped, err := fetch(ctx, raw)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	sub := model.Subscription{ID: model.NewID(), URL: raw, Name: name}
	e.state.Subscriptions = append(e.state.Subscriptions, sub)
	e.storeLocked(sub.ID, links, skipped)
	return e.saveLocked()
}

func (e *Engine) RemoveSubscription(id string) error {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !slices.ContainsFunc(e.state.Subscriptions, func(s model.Subscription) bool { return s.ID == id }) {
		return errors.New("подписка не найдена")
	}
	if cur := e.serverLocked(e.current); e.phase != Off && cur != nil && cur.SubID == id {
		return errors.New("сервер из этой подписки сейчас используется, сначала отключитесь")
	}
	e.state.Subscriptions = slices.DeleteFunc(e.state.Subscriptions, func(s model.Subscription) bool { return s.ID == id })
	e.state.Servers = slices.DeleteFunc(e.state.Servers, func(s model.Server) bool { return s.SubID == id })
	return e.saveLocked()
}

// UpdateSubscriptions обновляет подписки, которые не обновлялись дольше older.
// При ошибке старый список серверов остаётся.
func (e *Engine) UpdateSubscriptions(ctx context.Context, older time.Duration) error {
	e.subMu.Lock()
	defer e.subMu.Unlock()
	e.mu.Lock()
	subs := slices.Clone(e.state.Subscriptions)
	e.mu.Unlock()
	var errs []error
	for _, sub := range subs {
		if time.Since(sub.UpdatedAt) < older {
			continue
		}
		links, skipped, err := fetch(ctx, sub.URL)
		e.mu.Lock()
		if err == nil {
			e.storeLocked(sub.ID, links, skipped)
		} else {
			errs = append(errs, fmt.Errorf("%s: %w", sub.Name, err))
			for i := range e.state.Subscriptions {
				if e.state.Subscriptions[i].ID == sub.ID {
					e.state.Subscriptions[i].Error = err.Error()
				}
			}
		}
		if err := e.saveLocked(); err != nil {
			errs = append(errs, err)
		}
		e.mu.Unlock()
	}
	return errors.Join(errs...)
}

// storeLocked заменяет серверы подписки, сохраняя ID прежних ссылок: выбранный сервер не сбивается.
func (e *Engine) storeLocked(subID string, links []string, skipped int) {
	i := slices.IndexFunc(e.state.Subscriptions, func(s model.Subscription) bool { return s.ID == subID })
	if i < 0 {
		return // подписку удалили, пока она скачивалась
	}
	old := map[string]string{}
	var kept []model.Server
	for _, s := range e.state.Servers {
		if s.SubID == subID {
			old[s.Link] = s.ID
		} else {
			kept = append(kept, s)
		}
	}
	for _, l := range links {
		id := old[l]
		if id == "" {
			id = model.NewID()
		}
		kept = append(kept, model.Server{ID: id, SubID: subID, Link: l})
	}
	e.state.Servers = kept
	e.state.Subscriptions[i].UpdatedAt = time.Now()
	e.state.Subscriptions[i].Error = ""
	if skipped > 0 {
		e.state.Subscriptions[i].Error = fmt.Sprintf("пропущено неподдерживаемых серверов: %d", skipped)
	}
	if e.serverLocked(e.state.SelectedID) == nil && len(kept) > 0 {
		e.state.SelectedID = kept[0].ID
	}
}

// fetch скачивает подписку. ID устройства, модель и версия системы не передаются.
func fetch(ctx context.Context, raw string) ([]string, int, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return nil, 0, errors.New("неверный адрес подписки")
	}
	req.Header.Set("User-Agent", "Laz")
	client := http.Client{CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if r.URL.Scheme != "https" || len(via) > 5 {
			return errors.New("небезопасное перенаправление")
		}
		return nil
	}}
	resp, err := client.Do(req)
	if err != nil {
		var ue *url.Error // без разбора в текст попал бы адрес подписки с токеном
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return nil, 0, fmt.Errorf("подписка не загрузилась: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, 0, fmt.Errorf("сервер подписки ответил HTTP %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, 0, errors.New("подписка загрузилась не полностью")
	}
	return link.ParseList(string(b))
}

func (e *Engine) SetRules(rules []model.Rule) error {
	out := make([]model.Rule, 0, len(rules))
	for _, r := range rules {
		n, err := model.NormalizeRule(r)
		if err != nil {
			return err
		}
		out = append(out, n)
	}
	// Xray не стартует из-за опечатки в имени geosite-списка, поэтому проверяем до сохранения.
	conf, err := xray.RulesCheck(out)
	if err != nil {
		return err
	}
	if err := e.runner().Test(conf); err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.state.Rules = out
	if err := e.saveLocked(); err != nil {
		return err
	}
	e.reload()
	return nil
}

func (e *Engine) SetSettings(s model.Settings) error {
	s, err := model.NormalizeSettings(s)
	if err != nil {
		return err
	}
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.mu.Lock()
	old := e.state.Settings
	e.state.Settings = s
	err = e.saveLocked()
	running := e.cancel != nil
	e.mu.Unlock()
	if err != nil || !running {
		return err
	}
	hosts := !slices.Equal(old.BypassHosts, s.BypassHosts)
	if old.KillSwitch != s.KillSwitch || hosts {
		err = e.applyKillSwitch(true)
	}
	if hosts || old.RuDirect != s.RuDirect || old.Global != s.Global || old.DNSProtect != s.DNSProtect {
		e.reload()
	}
	return err
}

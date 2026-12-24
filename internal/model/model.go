// Package model описывает сохраняемое состояние: серверы, подписки, правила, настройки.
package model

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type Server struct {
	ID    string `json:"id"`
	SubID string `json:"sub_id,omitempty"`
	Link  string `json:"link"`
}

type Subscription struct {
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	Name      string    `json:"name"`
	UpdatedAt time.Time `json:"updated_at"`
	Error     string    `json:"error,omitempty"`
}

type Action string

const (
	Proxy  Action = "proxy"
	Direct Action = "direct"
	Block  Action = "block"
)

type Rule struct {
	Action  Action `json:"action"`
	Value   string `json:"value"`
	Enabled bool   `json:"enabled"`
}

type Settings struct {
	KillSwitch  bool     `json:"kill_switch"`
	AutoSelect  bool     `json:"auto_select"`
	RuDirect    bool     `json:"ru_direct"`
	Global      bool     `json:"global"`       // всё через VPN, правила «напрямую» не действуют
	BypassHosts []string `json:"bypass_hosts"` // IPv4-адреса мимо туннеля и kill switch
	SubHours    int      `json:"sub_hours"`    // период обновления подписок, 0 — вручную
	DNSProtect  bool     `json:"dns_protect"`  // запросы DNS через туннель
	GeoAuto     bool     `json:"geo_auto"`     // раз в неделю обновлять списки доменов и адресов
}

type State struct {
	Servers       []Server       `json:"servers"`
	Subscriptions []Subscription `json:"subscriptions"`
	Rules         []Rule         `json:"rules"`
	Settings      Settings       `json:"settings"`
	SelectedID    string         `json:"selected_id"`
	// Active и BootID нужны, чтобы после падения демона вернуть VPN,
	// но не включать его самому после перезагрузки.
	Active  bool   `json:"active"`
	BootID  string `json:"boot_id"`
	PFToken string `json:"pf_token,omitempty"`

	GeoCheckedAt time.Time `json:"geo_checked_at"`
	GeoError     string    `json:"geo_error,omitempty"`
}

func Default() State {
	return State{Settings: Settings{KillSwitch: true, AutoSelect: true, RuDirect: true, SubHours: 12, GeoAuto: true}}
}

func NewID() string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func Load(path string) (State, error) {
	s := Default()
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(b, &s); err != nil {
		return s, fmt.Errorf("файл состояния повреждён: %w", err)
	}
	return s, nil
}

// Save пишет состояние атомарно и только для владельца: внутри ключи серверов.
func Save(path string, s State) error {
	b, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".state-*") // создаётся с правами 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

var (
	domainRe = regexp.MustCompile(`^([a-z0-9_]([a-z0-9_-]*[a-z0-9_])?\.)*[a-z0-9]([a-z0-9-]*[a-z0-9])?$`)
	geoRe    = regexp.MustCompile(`^[a-z0-9!@_-]+$`)
)

// NormalizeRule приводит ввод пользователя («https://example.ru/x», «*.example.ru», «10.0.0.0/8») к виду для Xray.
func NormalizeRule(r Rule) (Rule, error) {
	switch r.Action {
	case Proxy, Direct, Block:
	default:
		return r, fmt.Errorf("неизвестное действие %q", r.Action)
	}
	v := strings.TrimSpace(r.Value)
	if v == "" {
		return r, errors.New("пустое правило")
	}
	if kind, rest, ok := strings.Cut(v, ":"); ok {
		switch kind {
		case "regexp":
			if _, err := regexp.Compile(rest); err != nil || rest == "" {
				return r, errors.New("неверное регулярное выражение")
			}
			r.Value = v
			return r, nil
		case "geosite", "geoip":
			rest = strings.ToLower(rest)
			if !geoRe.MatchString(rest) {
				return r, fmt.Errorf("неверное имя списка %q", rest)
			}
			r.Value = kind + ":" + rest
			return r, nil
		case "domain", "full", "keyword":
			rest = strings.ToLower(rest)
			if !domainRe.MatchString(rest) {
				return r, fmt.Errorf("неверный домен %q (кириллицу запишите в виде xn--…)", rest)
			}
			r.Value = kind + ":" + rest
			return r, nil
		}
	}
	if p, err := netip.ParsePrefix(v); err == nil {
		r.Value = p.Masked().String()
		return r, nil
	}
	if a, err := netip.ParseAddr(v); err == nil && a.Zone() == "" {
		r.Value = a.String()
		return r, nil
	}
	v = strings.ToLower(v)
	if _, rest, ok := strings.Cut(v, "://"); ok {
		v = rest
	}
	v, _, _ = strings.Cut(v, "/")
	if host, port, ok := strings.Cut(v, ":"); ok {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return r, fmt.Errorf("непонятное правило %q", r.Value)
		}
		v = host
	}
	v = strings.TrimPrefix(v, "*.")
	v = strings.Trim(v, ".")
	if !domainRe.MatchString(v) {
		return r, fmt.Errorf("неверный домен или адрес %q (кириллицу запишите в виде xn--…)", v)
	}
	r.Value = "domain:" + v
	return r, nil
}

// IsIP сообщает, относится ли нормализованное правило к адресам, а не к доменам.
func (r Rule) IsIP() bool {
	if strings.HasPrefix(r.Value, "geoip:") {
		return true
	}
	if _, err := netip.ParsePrefix(r.Value); err == nil {
		return true
	}
	_, err := netip.ParseAddr(r.Value)
	return err == nil
}

func NormalizeSettings(s Settings) (Settings, error) {
	hosts := []string{}
	for _, h := range s.BypassHosts {
		h = strings.TrimSpace(h)
		if h == "" {
			continue
		}
		a, err := netip.ParseAddr(h)
		if err != nil || !a.Is4() || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() {
			return s, fmt.Errorf("%q — не IPv4-адрес", h)
		}
		hosts = append(hosts, a.String())
	}
	s.BypassHosts = hosts
	if s.SubHours < 0 || s.SubHours > 24*30 {
		return s, errors.New("неверный период обновления подписок")
	}
	return s, nil
}

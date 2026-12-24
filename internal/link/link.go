// Package link разбирает ссылки vless:// и содержимое подписок.
package link

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

// VLESS — разобранная ссылка.
type VLESS struct {
	Name       string
	UUID       string
	Host       string
	Port       int
	Encryption string
	Flow       string
	Network    string // raw, xhttp, ws, grpc, httpupgrade
	Security   string // reality, tls, none

	SNI         string
	Fingerprint string
	ALPN        []string
	PublicKey   string
	ShortID     string
	SpiderX     string
	MLDSA65     string

	Path        string
	HostHeader  string
	Mode        string
	ServiceName string
	Extra       json.RawMessage
}

var uuidRe = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// Parse разбирает одну ссылку. Текст ошибок не содержит саму ссылку: в ней ключи.
func Parse(raw string) (*VLESS, error) {
	raw = strings.TrimSpace(raw)
	scheme, _, ok := strings.Cut(raw, "://")
	if !ok {
		return nil, errors.New("это не ссылка на сервер")
	}
	if !strings.EqualFold(scheme, "vless") {
		return nil, fmt.Errorf("протокол %s:// пока не поддерживается, нужен vless://", printable(scheme))
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil, errors.New("ссылка повреждена")
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil || port < 1 || port > 65535 {
		return nil, errors.New("в ссылке неверный порт")
	}
	q := u.Query()
	v := &VLESS{
		Name:        strings.TrimSpace(u.Fragment),
		UUID:        u.User.Username(),
		Host:        u.Hostname(),
		Port:        port,
		Encryption:  or(q.Get("encryption"), "none"),
		Flow:        q.Get("flow"),
		Network:     strings.ToLower(or(q.Get("type"), "raw")),
		Security:    strings.ToLower(or(q.Get("security"), "none")),
		SNI:         or(q.Get("sni"), q.Get("peer")),
		Fingerprint: or(q.Get("fp"), "chrome"),
		PublicKey:   q.Get("pbk"),
		ShortID:     q.Get("sid"),
		SpiderX:     q.Get("spx"),
		MLDSA65:     q.Get("pqv"),
		Path:        q.Get("path"),
		HostHeader:  q.Get("host"),
		Mode:        q.Get("mode"),
		ServiceName: q.Get("serviceName"),
	}
	if a := q.Get("alpn"); a != "" {
		v.ALPN = strings.Split(a, ",")
	}
	if v.Host == "" {
		return nil, errors.New("в ссылке нет адреса сервера")
	}
	if !uuidRe.MatchString(v.UUID) {
		return nil, errors.New("в ссылке неверный UUID")
	}
	if v.Name == "" {
		v.Name = v.Host
	}
	switch v.Network {
	case "tcp":
		v.Network = "raw"
	case "splithttp":
		v.Network = "xhttp"
	case "raw", "xhttp", "ws", "grpc", "httpupgrade":
	default:
		return nil, fmt.Errorf("транспорт %q не поддерживается", printable(v.Network))
	}
	if h := q.Get("headerType"); v.Network == "raw" && h != "" && h != "none" {
		return nil, fmt.Errorf("маскировка headerType=%s не поддерживается", printable(h))
	}
	switch v.Security {
	case "reality":
		if v.PublicKey == "" || v.SNI == "" {
			return nil, errors.New("в Reality-ссылке нет pbk или sni")
		}
	case "tls":
		if t := q.Get("allowInsecure"); t == "1" || t == "true" {
			return nil, errors.New("ссылка отключает проверку сертификата (allowInsecure), это небезопасно")
		}
		v.SNI = or(v.SNI, or(v.HostHeader, v.Host))
	case "none":
		if v.Encryption == "none" {
			return nil, errors.New("в ссылке нет шифрования (security=none)")
		}
	default:
		return nil, fmt.Errorf("защита %q не поддерживается", printable(v.Security))
	}
	if e := strings.TrimSpace(q.Get("extra")); e != "" {
		var obj map[string]any
		if json.Unmarshal([]byte(e), &obj) != nil {
			return nil, errors.New("поле extra в ссылке повреждено")
		}
		v.Extra = json.RawMessage(e)
	}
	return v, nil
}

// ParseList разбирает текст со ссылками или тело подписки (обычный текст либо base64).
// Возвращает исходные ссылки и число строк, которые не удалось использовать.
func ParseList(body string) (links []string, skipped int, err error) {
	body = strings.TrimSpace(strings.TrimPrefix(body, "\ufeff"))
	if body == "" {
		return nil, 0, errors.New("пустой список серверов")
	}
	if body[0] == '{' || body[0] == '[' {
		return nil, 0, errors.New("подписка отдаёт готовый JSON-конфиг, а нужен список ссылок")
	}
	if !strings.Contains(body, "://") {
		dec, ok := decodeBase64(body)
		if !ok || !strings.Contains(dec, "://") {
			return nil, 0, errors.New("в тексте нет ссылок на серверы")
		}
		body = dec
	}
	var firstErr error
	seen := map[string]bool{}
	for line := range strings.Lines(body) {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") || seen[line] {
			continue
		}
		seen[line] = true
		if _, perr := Parse(line); perr != nil {
			skipped++
			if firstErr == nil {
				firstErr = perr
			}
			continue
		}
		links = append(links, line)
	}
	if len(links) == 0 {
		if firstErr != nil {
			return nil, skipped, firstErr
		}
		return nil, skipped, errors.New("в тексте нет ссылок на серверы")
	}
	return links, skipped, nil
}

func decodeBase64(s string) (string, bool) {
	s = strings.Map(func(r rune) rune {
		switch r {
		case '\n', '\r', ' ', '\t', '=':
			return -1
		case '-':
			return '+'
		case '_':
			return '/'
		}
		return r
	}, s)
	b, err := base64.RawStdEncoding.DecodeString(s)
	return string(b), err == nil
}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

func printable(s string) string {
	if len(s) > 20 {
		s = s[:20]
	}
	return strings.Map(func(r rune) rune {
		if r < 32 {
			return -1
		}
		return r
	}, s)
}

package xray

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"laz/internal/geo"
	"laz/internal/model"
)

// Route — одно правило маршрутизации. Из этого списка собирается и конфиг Xray, и ответ «куда пойдёт сайт».
type Route struct {
	Domains []string
	IPs     []string
	Port    string
	Action  model.Action
	Reason  string
}

// Routes возвращает правила по порядку. Что не подошло ни под одно, идёт через VPN.
func Routes(rules []model.Rule, s model.Settings) []Route {
	var out []Route
	for _, r := range rules {
		if !r.Enabled || (s.Global && r.Action == model.Direct) {
			continue
		}
		route := Route{Action: r.Action, Reason: "ваше правило «" + strings.TrimPrefix(r.Value, "domain:") + "»"}
		if r.IsIP() {
			route.IPs = []string{r.Value}
		} else {
			route.Domains = []string{r.Value}
		}
		out = append(out, route)
	}
	out = append(out,
		// Незашифрованный DNS к внешним серверам всегда уводим в туннель.
		Route{Port: "53", Action: model.Proxy},
		Route{IPs: []string{"geoip:private"}, Action: model.Direct, Reason: "адрес локальной сети"})
	if s.RuDirect && !s.Global {
		out = append(out,
			Route{Domains: []string{"domain:ru", "domain:su", "domain:xn--p1ai"}, Action: model.Direct, Reason: "российский домен"},
			Route{Domains: []string{"geosite:category-ru"}, Action: model.Direct, Reason: "есть в списке российских сайтов"},
			Route{IPs: []string{"geoip:ru"}, Action: model.Direct, Reason: "сервер находится в России"})
	}
	return out
}

type compiled struct {
	Route
	domain []func(string) bool
	ip     []func(netip.Addr) bool
}

// Matcher применяет правила так же, как Xray.
type Matcher struct{ routes []compiled }

// NewMatcher читает нужные списки из папки assets.
func NewMatcher(assets string, routes []Route) (*Matcher, error) {
	m := &Matcher{}
	for _, r := range routes {
		c := compiled{Route: r}
		for _, v := range r.Domains {
			f, err := domainMatcher(assets, v)
			if err != nil {
				return nil, err
			}
			c.domain = append(c.domain, f)
		}
		for _, v := range r.IPs {
			f, err := ipMatcher(assets, v)
			if err != nil {
				return nil, err
			}
			c.ip = append(c.ip, f)
		}
		m.routes = append(m.routes, c)
	}
	return m, nil
}

// Match ищет первое подходящее правило. Xray сначала проходит весь список только по имени,
// и лишь если ничего не нашлось, узнаёт IP и проходит ещё раз: вызывайте в том же порядке.
func (m *Matcher) Match(name string, ips []netip.Addr) (Route, bool) {
	for _, r := range m.routes {
		if name != "" && slices.ContainsFunc(r.domain, func(f func(string) bool) bool { return f(name) }) {
			return r.Route, true
		}
		for _, f := range r.ip {
			if slices.ContainsFunc(ips, f) {
				return r.Route, true
			}
		}
	}
	return Route{}, false
}

func domainMatcher(assets, value string) (func(string) bool, error) {
	kind, v, _ := strings.Cut(value, ":")
	switch kind {
	case "domain":
		return func(s string) bool { return s == v || strings.HasSuffix(s, "."+v) }, nil
	case "full":
		return func(s string) bool { return s == v }, nil
	case "keyword":
		return func(s string) bool { return strings.Contains(s, v) }, nil
	case "regexp":
		re, err := regexp.Compile(v)
		if err != nil {
			return nil, err
		}
		return re.MatchString, nil
	case "geosite":
		d, err := geo.LoadDomains(filepath.Join(assets, "geosite.dat"), v)
		if err != nil {
			return nil, err
		}
		return d.Match, nil
	}
	return nil, fmt.Errorf("непонятное правило %q", value)
}

func ipMatcher(assets, value string) (func(netip.Addr) bool, error) {
	if v, ok := strings.CutPrefix(value, "geoip:"); ok {
		s, err := geo.LoadIPs(filepath.Join(assets, "geoip.dat"), v)
		if err != nil {
			return nil, err
		}
		return s.Match, nil
	}
	if a, err := netip.ParseAddr(value); err == nil {
		return func(b netip.Addr) bool { return a == b.Unmap() }, nil
	}
	p, err := netip.ParsePrefix(value)
	if err != nil {
		return nil, err
	}
	return func(b netip.Addr) bool { return p.Contains(b.Unmap()) }, nil
}

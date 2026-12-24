package engine

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"laz/internal/dns"
	"laz/internal/model"
	"laz/internal/xray"
)

// tunnel — то, что известно о текущем подключении. nil, пока связи с сервером нет.
type tunnel struct {
	name   string // интерфейс, пусто в режиме разработки
	client *http.Client
	stats  *xray.Stats
}

func (e *Engine) setTunnel(t *tunnel) {
	e.mu.Lock()
	old := e.tunnel
	e.tunnel = t
	e.mu.Unlock()
	if old != nil {
		old.client.CloseIdleConnections()
		old.stats.Close()
	}
}

// --- Трафик ---

type Traffic struct {
	Down       uint64 `json:"down"` // байт через VPN-сервер с момента включения
	Up         uint64 `json:"up"`
	DownRate   uint64 `json:"down_rate"` // байт в секунду
	UpRate     uint64 `json:"up_rate"`
	DirectDown uint64 `json:"direct_down"` // байт напрямую
	DirectUp   uint64 `json:"direct_up"`
}

// countTraffic раз в секунду спрашивает счётчики у Xray. Счётчики интерфейса не годятся: macOS учитывает
// входящий трафик туннеля дважды. После переподключения Xray считает с нуля, поэтому итог копится здесь.
func (e *Engine) countTraffic(ctx context.Context) {
	var from *tunnel
	var prev xray.Usage
	last := time.Now()
	for sleep(ctx, time.Second) {
		e.mu.Lock()
		t := e.tunnel
		if t == nil {
			e.traffic.DownRate, e.traffic.UpRate = 0, 0
		}
		e.mu.Unlock()
		if t == nil {
			continue
		}
		u, err := t.stats.Usage(ctx)
		if err != nil {
			continue
		}
		if from != t {
			from, prev = t, xray.Usage{}
		}
		now := time.Now()
		ms := uint64(max(now.Sub(last).Milliseconds(), 1))
		e.mu.Lock()
		e.traffic.Down += u.Down - prev.Down
		e.traffic.Up += u.Up - prev.Up
		e.traffic.DirectDown += u.DirectDown - prev.DirectDown
		e.traffic.DirectUp += u.DirectUp - prev.DirectUp
		e.traffic.DownRate, e.traffic.UpRate = (u.Down-prev.Down)*1000/ms, (u.Up-prev.Up)*1000/ms
		e.mu.Unlock()
		prev, last = u, now
	}
}

// --- Защита DNS ---

type protection struct {
	proxy *dns.Proxy
	stop  func()
	key   string // настройки, с которыми она запущена
}

// syncDNS включает или выключает защиту по настройкам. При ошибке остаётся обычный системный DNS.
func (e *Engine) syncDNS(ctx context.Context, tun string, rules []model.Rule, s model.Settings) {
	key := fmt.Sprint(tun, rules, s.RuDirect, s.Global)
	if e.protect != nil && s.DNSProtect && e.protect.key == key && !e.cfg.DNSOnTun {
		return
	}
	e.stopDNS()
	if !s.DNSProtect {
		return
	}
	p, err := e.startDNS(ctx, tun, rules, s)
	if err != nil {
		if ctx.Err() == nil {
			e.logf("защита DNS не включилась: " + err.Error())
			e.setDNS(false, err.Error())
		}
		return
	}
	p.key = key
	e.protect = p
	e.setDNS(true, "")
	e.logf("защита DNS включена")
}

func (e *Engine) stopDNS() {
	if e.protect != nil {
		e.protect.stop() // сначала вернуть системный DNS, потом закрыть посредника
		e.protect.proxy.Close()
		e.protect = nil
	}
	e.setDNS(false, "")
}

func (e *Engine) setDNS(on bool, msg string) {
	e.mu.Lock()
	e.dnsOn, e.dnsError = on, msg
	e.mu.Unlock()
}

func (e *Engine) startDNS(ctx context.Context, tun string, rules []model.Rule, s model.Settings) (*protection, error) {
	if e.cfg.DNSAddr == "" {
		return nil, errors.New("работает только с установленной службой")
	}
	local, err := e.localNames(tun, rules, s)
	if err != nil {
		return nil, err
	}
	probe := "laz-" + model.NewID() + ".example.com"
	var seen atomic.Bool
	p := &dns.Proxy{
		Local:  local,
		Remote: e.lookupRemote,
		System: e.systemDNS(),
		Seen: func(name string) bool {
			if name != probe {
				return false
			}
			seen.Store(true)
			return true
		},
	}
	if err := p.Start(e.cfg.DNSAddr); err != nil {
		return nil, fmt.Errorf("порт DNS занят другой программой: %w", err)
	}
	host, _, _ := net.SplitHostPort(p.Addr())
	stop, err := e.cfg.System.SetDNS(tun, host)
	if err != nil {
		p.Close()
		return nil, err
	}
	// Проверяем делом: запрос обычной программы должен прийти к нам.
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for range 3 {
		if e.cfg.System.Lookup(c, probe); seen.Load() {
			return &protection{proxy: p, stop: stop}, nil
		}
		sleep(c, 300*time.Millisecond)
	}
	stop()
	p.Close()
	return nil, errors.New("система не отправляет запросы в Laz, оставлен обычный DNS")
}

// systemDNS возвращает текущие DNS-серверы системы, перечитывая их не чаще раза в 5 секунд:
// они меняются вместе с Wi-Fi и рабочим VPN.
func (e *Engine) systemDNS() func() []string {
	var mu sync.Mutex
	var at time.Time
	var servers []string
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		if time.Since(at) > 5*time.Second {
			servers, _ = e.cfg.System.DNS()
			at = time.Now()
		}
		return servers
	}
}

func (e *Engine) tunName() string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.tunnel == nil {
		return ""
	}
	return e.tunnel.name
}

// localNames решает, какие имена спрашивать у системного DNS: рабочие (правила «Напрямую»),
// российские и имена без точки или из локальной сети.
// Домены поиска, которые раздаёт сеть, не учитываем: чужая точка доступа могла бы назвать «com».
// Верим им, только если они пришли от другого VPN, например рабочего.
func (e *Engine) localNames(own string, rules []model.Rule, s model.Settings) (func(string) bool, error) {
	// В режиме «Всё через VPN» рабочие имена всё равно знает только рабочий DNS.
	routes := xray.Routes(rules, model.Settings{RuDirect: s.RuDirect && !s.Global})
	routes = slices.DeleteFunc(routes, func(r xray.Route) bool { return len(r.Domains) == 0 })
	m, err := xray.NewMatcher(e.assets(), routes)
	if err != nil {
		return nil, err
	}
	servers, search := e.cfg.System.DNS()
	if !slices.ContainsFunc(servers, func(ip string) bool {
		iface := e.cfg.System.RouteIface(ip)
		return iface != own && e.cfg.System.IsTunnel(iface)
	}) {
		search = nil
	}
	suffixes := append([]string{"arpa", "local", "lan", "internal", "home"}, search...)
	return func(name string) bool {
		if !strings.Contains(name, ".") {
			return true
		}
		if slices.ContainsFunc(suffixes, func(s string) bool { return s != "" && strings.HasSuffix(name, "."+s) }) {
			return true
		}
		r, ok := m.Match(name, nil)
		return ok && r.Action == model.Direct
	}, nil
}

// lookupRemote отправляет запрос через туннель по HTTPS: содержимое не видит даже хостинг VPN-сервера.
func (e *Engine) lookupRemote(ctx context.Context, q []byte) ([]byte, error) {
	e.mu.Lock()
	t, ks := e.tunnel, e.ks
	e.mu.Unlock()
	if t == nil {
		if ks {
			return nil, errors.New("нет связи с VPN-сервером")
		}
		return nil, dns.ErrUseSystem // без kill switch сайты сейчас и так открываются напрямую
	}
	body := slices.Clone(q)
	body[0], body[1] = 0, 0
	var err error
	for _, u := range e.cfg.DoH {
		var r []byte
		if r, err = doh(ctx, t.client, u, body); err == nil {
			r[0], r[1] = q[0], q[1]
			return r, nil
		}
	}
	return nil, err
}

func doh(ctx context.Context, client *http.Client, url string, q []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(q))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/dns-message")
	req.Header.Set("User-Agent", "") // не сообщаем лишнего
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	r, err := io.ReadAll(io.LimitReader(resp.Body, 65535))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK || len(r) < 12 {
		return nil, fmt.Errorf("DNS ответил HTTP %d", resp.StatusCode)
	}
	return r, nil
}

// --- Проверка сайта ---

type CheckResult struct {
	Host   string `json:"host"`
	IP     string `json:"ip"`
	Route  string `json:"route"` // proxy, direct, block или other — другой VPN
	Reason string `json:"reason"`
}

// Check отвечает, каким путём пойдёт сайт с текущими правилами. К самому сайту не обращается.
func (e *Engine) Check(ctx context.Context, text string) (CheckResult, error) {
	var res CheckResult
	n, err := model.NormalizeRule(model.Rule{Action: model.Proxy, Value: text})
	if err != nil {
		return res, err
	}
	host, isDomain := strings.CutPrefix(n.Value, "domain:")
	ip, perr := netip.ParseAddr(n.Value)
	if !isDomain && perr != nil || isDomain && !strings.Contains(host, ".") {
		return res, errors.New("введите адрес сайта, например example.com")
	}
	res.Host = host

	e.mu.Lock()
	rules, s, t, dnsOn := slices.Clone(e.state.Rules), e.state.Settings, e.tunnel, e.dnsOn
	e.mu.Unlock()
	m, err := xray.NewMatcher(e.assets(), xray.Routes(rules, s))
	if err != nil {
		return res, err
	}
	name := host
	var ips, remote []netip.Addr
	if !isDomain {
		name, ips = "", []netip.Addr{ip}
	} else {
		local, err := e.localNames(e.tunName(), rules, s)
		if err != nil {
			return res, err
		}
		if t != nil {
			if r, err := e.lookupRemote(ctx, dns.QueryA(host)); err == nil {
				remote = dns.ParseA(r)
			}
		}
		if dnsOn && !local(host) {
			ips = remote
		}
		if len(ips) == 0 {
			c, cancel := context.WithTimeout(ctx, 5*time.Second)
			ips, _ = net.DefaultResolver.LookupNetIP(c, "ip4", host)
			cancel()
		}
	}
	if len(ips) > 0 {
		res.IP = ips[0].Unmap().String()
		// Маршруты системы важнее правил: что забрал рабочий VPN, до Laz не доходит.
		iface := e.cfg.System.RouteIface(res.IP)
		switch {
		case slices.Contains(s.BypassHosts, res.IP):
			res.Route, res.Reason = "direct", "адрес в списке «мимо VPN»"
			return res, nil
		case e.cfg.System.IsTunnel(iface) && (t == nil || t.name != iface):
			res.Route, res.Reason = "other", "этот адрес забирает другой VPN ("+iface+")"
			return res, nil
		case t != nil && t.name != "" && iface != "" && iface != t.name:
			res.Route, res.Reason = "direct", "адрес локальной сети"
			return res, nil
		}
	}
	route, ok := m.Match(name, nil)
	if !ok {
		if len(remote) > 0 {
			ips = remote // Xray узнаёт адрес сам, через туннель
		}
		route, ok = m.Match(name, ips)
	}
	switch {
	case ok:
		res.Route, res.Reason = string(route.Action), route.Reason
	case s.Global:
		res.Route, res.Reason = "proxy", "включён режим «Всё через VPN»"
	default:
		res.Route, res.Reason = "proxy", "не российский, своих правил для него нет"
	}
	if isDomain && res.IP == "" {
		res.Reason += "; адрес узнать не удалось, возможно, такого сайта нет"
	}
	return res, nil
}

// --- Списки доменов и адресов ---

var geoFiles = []string{"geoip.dat", "geosite.dat"}

// assets возвращает папку со списками: скачанными, а если их нет, то из сборки.
func (e *Engine) assets() string {
	if e.cfg.GeoDir != "" {
		ok := true
		for _, f := range geoFiles {
			_, err := os.Stat(filepath.Join(e.cfg.GeoDir, f))
			ok = ok && err == nil
		}
		if ok {
			return e.cfg.GeoDir
		}
	}
	return e.cfg.Runner.Dir
}

func (e *Engine) runner() xray.Runner {
	r := e.cfg.Runner
	r.Assets = e.assets()
	return r
}

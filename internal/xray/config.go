// Package xray собирает конфиг Xray и управляет его процессом.
package xray

import (
	"encoding/json"
	"net/netip"
	"strings"

	"laz/internal/link"
	"laz/internal/model"
)

type obj = map[string]any

// Target — сервер, адрес которого уже переведён в IP: внутри туннеля его имя не разрешить.
type Target struct {
	ID   string
	Link *link.VLESS
	IP   string
}

// Probe — локальный SOCKS для проверок. Всегда с паролем и случайным портом,
// чтобы другие программы не могли через него узнать адрес сервера.
type Probe struct {
	Port     int
	Password string
}

type Options struct {
	Target   Target
	Probe    Probe
	Iface    string   // физический интерфейс; пусто в режиме разработки
	TunName  string   // пусто — без TUN
	Routes   []string // что направить в туннель; пусто — маршруты уже настроены системой (Android)
	Rules    []model.Rule
	Settings model.Settings
}

const (
	TunGateway = "10.255.77.1/30"
	probeUser  = "main"
)

// Main собирает основной конфиг.
func Main(o Options) ([]byte, error) {
	inbounds := []obj{probeInbound(o.Probe, []string{probeUser})}
	if o.TunName != "" {
		tun := obj{"name": o.TunName, "mtu": 1500}
		if len(o.Routes) > 0 {
			tun["gateway"], tun["autoSystemRoutingTable"] = []string{TunGateway}, o.Routes
			tun["autoOutboundsInterface"] = o.Iface
		}
		inbounds = append(inbounds, obj{
			"tag": "tun", "protocol": "tun", "port": 0,
			"settings": tun,
			"sniffing": obj{"enabled": true, "destOverride": []string{"http", "tls", "quic"}},
		})
	}
	return json.Marshal(obj{
		// access=none: адреса сайтов никуда не пишем.
		"log": obj{"loglevel": "warning", "access": "none"},
		"dns": obj{
			"servers":       []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"},
			"queryStrategy": "UseIPv4",
			"tag":           "dns",
		},
		"stats":    obj{},
		"api":      obj{"tag": "api", "services": []string{"StatsService"}}, // только чтение счётчиков
		"policy":   obj{"system": obj{"statsOutboundUplink": true, "statsOutboundDownlink": true}},
		"inbounds": inbounds,
		"outbounds": []obj{
			outbound("proxy", o.Target, o.Iface),
			{"tag": "direct", "protocol": "freedom", "streamSettings": obj{"sockopt": sockopt(o.Iface)}},
			{"tag": "block", "protocol": "blackhole"},
		},
		"routing": obj{"domainStrategy": "IPIfNonMatch", "rules": append(
			[]obj{{"inboundTag": []string{"probe"}, "domain": []string{"full:" + statsHost}, "outboundTag": "api"}}, rules(o)...)},
	})
}

func rules(o Options) []obj {
	return append([]obj{{"inboundTag": []string{"probe", "dns"}, "outboundTag": "proxy"}}, render(Routes(o.Rules, o.Settings))...)
}

func render(routes []Route) []obj {
	out := make([]obj, 0, len(routes))
	for _, r := range routes {
		rule := obj{"outboundTag": string(r.Action)}
		if len(r.Domains) > 0 {
			rule["domain"] = r.Domains
		}
		if len(r.IPs) > 0 {
			rule["ip"] = r.IPs
		}
		if r.Port != "" {
			rule["port"], rule["network"] = r.Port, "tcp,udp"
		}
		out = append(out, rule)
	}
	return out
}

// RulesCheck собирает минимальный конфиг, чтобы Xray проверил правила вместе со списками.
// Выключенные правила тоже проверяются.
func RulesCheck(list []model.Rule) ([]byte, error) {
	all := make([]model.Rule, len(list))
	for i, r := range list {
		r.Enabled = true
		all[i] = r
	}
	return json.Marshal(obj{
		"log":       obj{"loglevel": "error", "access": "none"},
		"outbounds": []obj{{"tag": "proxy", "protocol": "freedom"}, {"tag": "direct", "protocol": "freedom"}, {"tag": "block", "protocol": "blackhole"}},
		"routing":   obj{"rules": rules(Options{Rules: all, Settings: model.Settings{RuDirect: true}})},
	})
}

// Prober собирает конфиг для замера задержки: один вход, имя пользователя выбирает сервер.
func Prober(p Probe, targets []Target, iface string) ([]byte, error) {
	var users []string
	var outs, rules []obj
	for _, t := range targets {
		users = append(users, t.ID)
		outs = append(outs, outbound("p-"+t.ID, t, iface))
		rules = append(rules, obj{"user": []string{t.ID}, "outboundTag": "p-" + t.ID})
	}
	return json.Marshal(obj{
		"log":       obj{"loglevel": "error", "access": "none"},
		"inbounds":  []obj{probeInbound(p, users)},
		"outbounds": append(outs, obj{"tag": "block", "protocol": "blackhole"}),
		"routing":   obj{"rules": append(rules, obj{"network": "tcp,udp", "outboundTag": "block"})},
	})
}

func probeInbound(p Probe, users []string) obj {
	accounts := make([]obj, 0, len(users))
	for _, u := range users {
		accounts = append(accounts, obj{"user": u, "pass": p.Password})
	}
	return obj{
		"tag": "probe", "protocol": "socks", "listen": "127.0.0.1", "port": p.Port,
		"settings": obj{"auth": "password", "accounts": accounts, "udp": false},
	}
}

func sockopt(iface string) obj {
	if iface == "" {
		return obj{}
	}
	return obj{"interface": iface}
}

func outbound(tag string, t Target, iface string) obj {
	v := t.Link
	if a, err := netip.ParseAddr(t.IP); err == nil && a.IsLoopback() {
		iface = "" // до локального адреса через Wi-Fi не дойти
	}
	stream := obj{"network": v.Network, "security": v.Security, "sockopt": sockopt(iface)}
	switch v.Security {
	case "reality":
		s := obj{"serverName": v.SNI, "fingerprint": v.Fingerprint, "publicKey": v.PublicKey, "shortId": v.ShortID, "spiderX": v.SpiderX}
		if v.MLDSA65 != "" {
			s["mldsa65Verify"] = v.MLDSA65
		}
		stream["realitySettings"] = s
	case "tls":
		s := obj{"serverName": v.SNI, "fingerprint": v.Fingerprint}
		if len(v.ALPN) > 0 {
			s["alpn"] = v.ALPN
		}
		stream["tlsSettings"] = s
	}
	path := v.Path
	if path == "" {
		path = "/"
	}
	switch v.Network {
	case "xhttp":
		s := obj{"path": path, "host": v.HostHeader}
		if v.Mode != "" {
			s["mode"] = v.Mode
		}
		if len(v.Extra) > 0 {
			s["extra"] = v.Extra
		}
		stream["xhttpSettings"] = s
	case "ws":
		stream["wsSettings"] = obj{"path": path, "host": v.HostHeader}
	case "httpupgrade":
		stream["httpupgradeSettings"] = obj{"path": path, "host": v.HostHeader}
	case "grpc":
		stream["grpcSettings"] = obj{"serviceName": v.ServiceName, "multiMode": strings.EqualFold(v.Mode, "multi")}
	}
	settings := obj{"address": t.IP, "port": v.Port, "id": v.UUID, "encryption": v.Encryption}
	if v.Flow != "" {
		// Без -udp443 Xray молча отбрасывает UDP на порт 443: HTTP/3 и DNS в Android ждут впустую до полуминуты.
		// На сервер уходит обычное имя режима, там ничего менять не нужно.
		settings["flow"] = strings.TrimSuffix(v.Flow, "-udp443") + "-udp443"
	}
	return obj{
		"tag": tag, "protocol": "vless",
		"settings":       settings,
		"streamSettings": stream,
	}
}

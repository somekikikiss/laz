package xray

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"testing"
	"time"

	"laz/internal/model"
)

// Ответ «куда пойдёт сайт» должен совпадать с тем, что делает сам Xray.
func TestMatcherAgreesWithXray(t *testing.T) {
	dir := os.Getenv("LAZ_XRAY_DIR")
	if dir == "" {
		t.Skip("задайте LAZ_XRAY_DIR — папку с xray")
	}
	hosts := map[string]string{ // имя → адрес, чтобы не зависеть от сети
		"ya.ru": "5.255.255.242", "www.vk.com": "87.240.132.72", "example.com": "93.184.215.14", "github.com": "140.82.121.3",
		"unknown-ru-host.example": "77.88.55.242", "my.example.org": "93.184.215.14", "sub.my.example.org": "93.184.215.14",
		"notmy.example.org": "93.184.215.14", "blocked.ru": "5.255.255.242", "printer.example": "192.168.1.50",
		"net.example": "203.0.113.7", "xn--80aesfpebagmfblc0a.xn--p1ai": "5.255.255.1", "kwtest.example": "93.184.215.14",
		"re12.example": "93.184.215.14", "steamcommunity.com": "23.1.1.1", "exact.example": "93.184.215.14", "a.exact.example": "93.184.215.14",
	}
	rules := []model.Rule{
		{Action: model.Direct, Value: "domain:my.example.org", Enabled: true},
		{Action: model.Block, Value: "203.0.113.0/24", Enabled: true},
		{Action: model.Proxy, Value: "domain:blocked.ru", Enabled: true},
		{Action: model.Direct, Value: "keyword:kwtest", Enabled: true},
		{Action: model.Direct, Value: `regexp:^re\d+\.example$`, Enabled: true},
		{Action: model.Direct, Value: "geosite:steam", Enabled: true},
		{Action: model.Direct, Value: "full:exact.example", Enabled: true},
		{Action: model.Block, Value: "domain:example.com", Enabled: false},
	}
	for name, s := range map[string]model.Settings{"по правилам": {RuDirect: true}, "без РФ": {}, "всё через VPN": {RuDirect: true, Global: true}} {
		t.Run(name, func(t *testing.T) {
			var outs []obj
			for _, tag := range []string{"proxy", "direct", "block"} {
				site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, tag) }))
				t.Cleanup(site.Close)
				outs = append(outs, obj{"tag": tag, "protocol": "freedom", "settings": obj{
					"redirect": site.Listener.Addr().String(), "finalRules": []obj{{"action": "allow"}}}})
			}
			p, err := NewProbe()
			if err != nil {
				t.Fatal(err)
			}
			routes := Routes(rules, s)
			conf, _ := json.Marshal(obj{
				"log": obj{"loglevel": "warning"}, "dns": obj{"hosts": hosts, "servers": []string{"127.0.0.1"}},
				"inbounds": []obj{probeInbound(p, []string{probeUser})}, "outbounds": outs,
				"routing": obj{"domainStrategy": "IPIfNonMatch", "rules": render(routes)},
			})
			proc, err := Runner{Dir: dir}.Start(conf, p)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(proc.Stop)
			m, err := NewMatcher(dir, routes)
			if err != nil {
				t.Fatal(err)
			}
			client := p.Client()
			for host, ip := range hosts {
				for _, target := range []string{host, ip} {
					ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
					req, _ := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://%s/", target), nil)
					resp, err := client.Do(req)
					if err != nil {
						t.Fatal(target, err)
					}
					b, _ := io.ReadAll(resp.Body)
					_ = resp.Body.Close()
					cancel()
					addr := []netip.Addr{netip.MustParseAddr(ip)}
					var r Route
					var ok bool
					if target == host {
						if r, ok = m.Match(host, nil); !ok {
							r, ok = m.Match(host, addr)
						}
					} else {
						r, ok = m.Match("", addr)
					}
					got := "proxy"
					if ok {
						got = string(r.Action)
					}
					if got != string(b) {
						t.Errorf("%s: у нас %s (%s), у Xray %s", target, got, r.Reason, b)
					}
				}
			}
		})
	}
}

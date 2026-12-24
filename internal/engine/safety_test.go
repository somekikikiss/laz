package engine

import (
	"context"
	"errors"
	"net"
	"slices"
	"strings"
	"testing"
	"time"

	"laz/internal/dns"
	"laz/internal/model"
	"laz/internal/xray"
)

func count(f *fakeSystem, call string) (n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range f.calls {
		if c == call {
			n++
		}
	}
	return n
}

// startSafe включает VPN на поддельной системе, где kill switch считается настоящим.
func startSafe(t *testing.T, f *fakeSystem) *Engine {
	t.Helper()
	dir := xrayDir(t)
	e := newEngine(t, dir, f)
	if _, _, err := e.AddLinks(newServer(t, dir, "raw").link); err != nil {
		t.Fatal(err)
	}
	return e
}

func (f *fakeSystem) failKillSwitch(err error) {
	f.mu.Lock()
	f.ksErr = err
	f.mu.Unlock()
}

// Ошибка при смене правил не должна снимать уже работающую защиту.
func TestKillSwitchSurvivesErrors(t *testing.T) {
	t.Parallel()
	f := &fakeSystem{net: home}
	e := startSafe(t, f)
	if err := e.Connect(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "подключение", isOn)
	f.failKillSwitch(errors.New("pf занят"))

	s := e.Snapshot().Settings
	s.BypassHosts = []string{"192.0.2.77"}
	if err := e.SetSettings(s); err == nil {
		t.Error("об ошибке не сообщили")
	}
	if err := e.Connect(e.Snapshot().Servers[0].ID); err != nil {
		t.Error("переключение сорвалось:", err)
	}
	waitFor(t, e, "подключение после ошибки", isOn)
	if !e.Snapshot().KillSwitchOn || count(f, "ks-off") != 0 {
		t.Error("защита снята:", f.calls)
	}
}

func TestKillSwitchComesBack(t *testing.T) {
	t.Parallel()
	f := &fakeSystem{net: home}
	e := startSafe(t, f)
	e.cfg.Guard = 50 * time.Millisecond
	if err := e.Connect(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "подключение", isOn)
	f.failKillSwitch(errors.New("pf занят"))
	f.dropped.Store(true)
	waitFor(t, e, "честный показ", func(s Snapshot) bool { return !s.KillSwitchOn })
	f.failKillSwitch(nil)
	waitFor(t, e, "возврат защиты", func(s Snapshot) bool { return s.KillSwitchOn })
	if f.dropped.Load() {
		t.Error("правила не вернулись")
	}
}

// Где настройка DNS живёт вместе с туннелем, её нужно ставить заново после каждого переподключения.
func TestDNSReappliedForNewTunnel(t *testing.T) {
	t.Parallel()
	f := &fakeSystem{net: home}
	e := startSafe(t, f)
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.LocalAddr().String()
	_ = l.Close()
	e.cfg.DNSAddr, e.cfg.DNSOnTun = addr, true
	f.lookup = func(name string) { _, _ = dns.Exchange(t.Context(), "udp", addr, dns.QueryA(name)) }
	e.state.Settings.DNSProtect = true
	if err := e.Connect(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "защита DNS", func(s Snapshot) bool { return s.DNSOn })
	moved := home
	moved.Addr = "198.51.100.5"
	f.set(moved, nil)
	waitFor(t, e, "переподключение", func(s Snapshot) bool { return s.Phase == Reconnecting })
	waitFor(t, e, "защита DNS снова", func(s Snapshot) bool { return isOn(s) && s.DNSOn && count(f, "dns+127.0.0.1") == 2 })
}

// Домены поиска от точки доступа не должны уводить запросы мимо защиты.
func TestSearchDomainsOnlyFromVPN(t *testing.T) {
	dir := xrayDir(t)
	for route, want := range map[string]bool{"en0": false, "utun5": false, "utun9": true} {
		e := newEngine(t, dir, &fakeSystem{net: home, route: route})
		local, err := e.localNames("utun5", nil, model.Settings{RuDirect: true})
		if err != nil {
			t.Fatal(err)
		}
		if got := local("wiki.corp"); got != want {
			t.Errorf("DNS через %s: в сеть=%v, нужно %v", route, got, want)
		}
	}
}

// Сервер, который Xray не понимает, не мешает измерить остальные.
func TestBadServerDoesNotBreakOthers(t *testing.T) {
	dir := xrayDir(t)
	e := newEngine(t, dir, &fakeSystem{net: home})
	good, err := e.resolve(t.Context(), model.Server{ID: "good", Link: newServer(t, dir, "raw").link})
	if err != nil {
		t.Fatal(err)
	}
	bad := good
	link := *good.Link
	link.PublicKey, link.Security, link.Flow = "K", "reality", "zzz"
	bad.ID, bad.Link = "bad", &link
	p, err := xray.NewProbe()
	if err != nil {
		t.Fatal(err)
	}
	got := e.accepted(context.Background(), p, []xray.Target{bad, good}, "")
	if !slices.ContainsFunc(got, func(t xray.Target) bool { return t.ID == "good" }) || len(got) != 1 {
		t.Error(got)
	}
}

// Правила и ссылки не должны пропускать в Xray пути к файлам.
func TestLinkCannotReachFiles(t *testing.T) {
	e := newEngine(t, "/nonexistent", &fakeSystem{net: home})
	if n, _, err := e.AddLinks("vless://" + uuid + "@192.0.2.1:443?type=xhttp&security=tls&sni=a.example&extra=%7B%22downloadSettings%22%3A%7B%22address%22%3A%22192.0.2.1%22%2C%22port%22%3A443%2C%22network%22%3A%22xhttp%22%2C%22security%22%3A%22tls%22%2C%22tlsSettings%22%3A%7B%22masterKeyLog%22%3A%22%2Fvictim%22%7D%7D%7D"); err != nil || n != 1 {
		t.Fatal(n, err)
	}
	tg, err := e.resolve(t.Context(), e.state.Servers[0])
	if err != nil {
		t.Fatal(err)
	}
	conf, err := xray.Prober(xray.Probe{Port: 1, Password: "x"}, []xray.Target{tg}, "")
	if err != nil || strings.Contains(string(conf), "victim") {
		t.Fatal(err, string(conf))
	}
}

// Без этого в Windows с публичным DNS на сетевой карте при включённом kill switch не открывались сайты.
func TestKillSwitchFollowsNetworkDNS(t *testing.T) {
	t.Parallel()
	f := &fakeSystem{net: home, dns: []string{"9.9.9.9"}}
	e := startSafe(t, f)
	if err := e.Connect(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "подключение", isOn)
	if count(f, "ks-dns+9.9.9.9") == 0 {
		t.Error("DNS-сервер сети не разрешён:", f.calls)
	}
	f.mu.Lock()
	f.dns = []string{"1.1.1.1"}
	f.net.Addr = "198.51.100.5"
	f.mu.Unlock()
	waitFor(t, e, "новый DNS после смены сети", func(Snapshot) bool { return count(f, "ks-dns+1.1.1.1") > 0 })
}

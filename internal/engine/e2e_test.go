package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"laz/internal/model"
	"laz/internal/system"
	"laz/internal/xray"
)

// fakeSystem записывает изменения системы вместо того, чтобы их делать.
type fakeSystem struct {
	mu    sync.Mutex
	net   system.Network
	err   error
	other string
	calls []string
	dns   []string // публичные DNS-серверы сети

	ksErr   error       // чем ответит KillSwitchOn
	dropped atomic.Bool // правила сбросила другая программа

	route  string // интерфейс для любого адреса
	lookup func(name string)
}

func (f *fakeSystem) add(s string) { f.mu.Lock(); f.calls = append(f.calls, s); f.mu.Unlock() }
func (f *fakeSystem) set(n system.Network, err error) {
	f.mu.Lock()
	f.net, f.err = n, err
	f.mu.Unlock()
}
func (f *fakeSystem) Network() (system.Network, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.net, f.err
}
func (f *fakeSystem) OtherVPN(string) string                     { return f.other }
func (f *fakeSystem) FreeTun() string                            { return "" } // TUN требует root
func (f *fakeSystem) AddBypass(h string, _ system.Network) error { f.add("bypass+" + h); return nil }
func (f *fakeSystem) DeleteBypass(h string, _ system.Network)    { f.add("bypass-" + h) }
func (f *fakeSystem) KillSwitchOff(token string) error           { f.add("ks-off"); return nil }
func (f *fakeSystem) KillSwitchActive() bool                     { return !f.dropped.Load() }
func (f *fakeSystem) SetDNS(_, ip string) (func(), error) {
	f.add("dns+" + ip)
	return func() { f.add("dns-") }, nil
}
func (f *fakeSystem) Lookup(_ context.Context, name string) {
	if f.lookup != nil {
		f.lookup(name)
	}
}
func (f *fakeSystem) IsTunnel(iface string) bool { return strings.HasPrefix(iface, "utun") }
func (f *fakeSystem) DNS() ([]string, []string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string{"127.0.0.2", "192.168.1.1"}, f.dns...), []string{"corp"}
}
func (f *fakeSystem) RouteIface(string) string { f.mu.Lock(); defer f.mu.Unlock(); return f.route }
func (f *fakeSystem) KillSwitchOn(_ string, _, dns []string) (string, error) {
	if len(dns) > 0 {
		f.add("ks-dns+" + strings.Join(dns, ","))
	}
	f.add("ks-on")
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.ksErr == nil {
		f.dropped.Store(false)
	}
	return "1", f.ksErr
}

const uuid = "11111111-2222-3333-4444-555555555555"

func xrayDir(t *testing.T) string {
	dir := os.Getenv("LAZ_XRAY_DIR")
	if dir == "" {
		t.Skip("задайте LAZ_XRAY_DIR — папку с xray")
	}
	return dir
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

type server struct {
	t    *testing.T
	dir  string
	conf []byte
	proc *xray.Process
	port int
	link string
}

func (s *server) start() {
	p, err := xray.Runner{Dir: s.dir}.Start(s.conf, xray.Probe{Port: s.port})
	if err != nil {
		s.t.Fatal(err)
	}
	s.proc = p
	s.t.Cleanup(p.Stop)
}

// newServer поднимает настоящий Xray с Reality на 127.0.0.1.
func newServer(t *testing.T, dir, network string) *server {
	out, err := exec.Command(filepath.Join(dir, "xray"), "x25519").CombinedOutput()
	if err != nil {
		t.Fatal(err, string(out))
	}
	keys := regexp.MustCompile(`(?m):\s*(\S{43})\s*$`).FindAllStringSubmatch(string(out), -1)
	if len(keys) < 2 {
		t.Fatal("не разобрал вывод x25519")
	}
	site := httptest.NewUnstartedServer(http.NotFoundHandler())
	site.EnableHTTP2 = true
	site.StartTLS()
	t.Cleanup(site.Close)

	s := &server{t: t, dir: dir, port: freePort(t)}
	stream := map[string]any{"network": network, "security": "reality", "realitySettings": map[string]any{
		"target": site.Listener.Addr().String(), "serverNames": []string{"example.com"},
		"privateKey": keys[0][1], "shortIds": []string{"ab12"},
	}}
	client := map[string]any{"id": uuid}
	q := url.Values{"type": {network}, "security": {"reality"}, "sni": {"example.com"}, "pbk": {keys[1][1]}, "sid": {"ab12"}, "fp": {"firefox"}}
	if network == "xhttp" {
		stream["xhttpSettings"] = map[string]any{"path": "/laz"}
		q.Set("path", "/laz")
		q.Set("mode", "auto")
	} else {
		client["flow"] = "xtls-rprx-vision"
		q.Set("flow", "xtls-rprx-vision")
	}
	s.conf, _ = json.Marshal(map[string]any{
		"log": map[string]any{"loglevel": "warning"},
		"inbounds": []any{map[string]any{"listen": "127.0.0.1", "port": s.port, "protocol": "vless",
			"settings": map[string]any{"decryption": "none", "clients": []any{client}}, "streamSettings": stream}},
		"outbounds": []any{map[string]any{"protocol": "freedom", "settings": map[string]any{
			"finalRules": []any{map[string]any{"action": "allow"}}}}},
	})
	s.link = fmt.Sprintf("vless://%s@127.0.0.1:%d?%s#%s", uuid, s.port, q.Encode(), network)
	s.start()
	return s
}

func newEngine(t *testing.T, dir string, sys *fakeSystem) *Engine {
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) }))
	t.Cleanup(site.Close)
	e, err := New(Config{StatePath: filepath.Join(t.TempDir(), "state.json"), BootID: "boot", System: sys,
		Runner: xray.Runner{Dir: dir}, Tun: true, ProbeURLs: []string{site.URL}, Tick: 100 * time.Millisecond, Health: 200 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = e.Disconnect() })
	return e
}

func waitFor(t *testing.T, e *Engine, what string, ok func(Snapshot) bool) {
	t.Helper()
	for end := time.Now().Add(25 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		if ok(e.Snapshot()) {
			return
		}
	}
	t.Fatalf("не дождался: %s; фаза %s\n%s", what, e.Snapshot().Phase, strings.Join(e.Logs(), "\n"))
}

func isOn(s Snapshot) bool { return s.Phase == On }

var home = system.Network{Gateway: "192.0.2.1", Addr: "192.0.2.2"}

func TestRealityTransports(t *testing.T) {
	dir := xrayDir(t)
	for _, network := range []string{"raw", "xhttp"} {
		t.Run(network, func(t *testing.T) {
			t.Parallel()
			s, sys := newServer(t, dir, network), &fakeSystem{net: home}
			e := newEngine(t, dir, sys)
			if _, _, err := e.AddLinks(s.link); err != nil {
				t.Fatal(err)
			}
			if err := e.Connect(""); err != nil {
				t.Fatal(err)
			}
			waitFor(t, e, "подключение", isOn)
			if b, _ := json.Marshal(e.Snapshot()); strings.Contains(string(b), uuid) {
				t.Error("ключ попал в снимок состояния")
			}
			if strings.Contains(strings.Join(e.Logs(), "\n"), uuid) {
				t.Error("ключ попал в журнал")
			}
			if err := e.Disconnect(); err != nil {
				t.Fatal(err)
			}
			if got := strings.Join(sys.calls, " "); got != "ks-on ks-off" {
				t.Error(got)
			}
		})
	}
}

func TestReconnect(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	s, sys := newServer(t, dir, "raw"), &fakeSystem{net: home}
	e := newEngine(t, dir, sys)
	_, _, _ = e.AddLinks(s.link)
	if err := e.Connect(""); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "подключение", isOn)

	s.proc.Stop()
	waitFor(t, e, "обрыв замечен", func(s Snapshot) bool { return s.Phase == Reconnecting })
	if !e.Snapshot().KillSwitchOn {
		t.Error("kill switch снялся при обрыве")
	}
	s.start()
	waitFor(t, e, "связь вернулась", isOn)

	sys.set(system.Network{}, errors.New("нет сети"))
	waitFor(t, e, "ожидание сети", func(s Snapshot) bool { return s.Message == "Жду сеть" })
	moved := home
	moved.Addr = "198.51.100.5"
	sys.set(moved, nil)
	waitFor(t, e, "связь в новой сети", isOn)

	_ = e.Disconnect()
	if n := strings.Count(strings.Join(sys.calls, " "), "ks-off"); n != 1 {
		t.Errorf("kill switch снимался %d раз, нужен один — при отключении", n)
	}
}

func TestAutoSelectFailover(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	a, b := newServer(t, dir, "raw"), newServer(t, dir, "xhttp")
	e := newEngine(t, dir, &fakeSystem{net: home})
	if n, _, err := e.AddLinks(a.link + "\n" + b.link); err != nil || n != 2 {
		t.Fatal(n, err)
	}
	ids := e.Snapshot().Servers
	if err := e.Connect(ids[0].ID); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "первый сервер", func(s Snapshot) bool { return isOn(s) && s.CurrentID == ids[0].ID })
	a.proc.Stop()
	waitFor(t, e, "переход на запасной", func(s Snapshot) bool { return isOn(s) && s.CurrentID == ids[1].ID })
	if d := e.Snapshot().Servers[0].DelayMS; d != -1 {
		t.Errorf("мёртвый сервер не отмечен: %d", d)
	}
}

func TestRulesAndReload(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	s := newServer(t, dir, "raw")
	e := newEngine(t, dir, &fakeSystem{net: home})
	_, _, _ = e.AddLinks(s.link)
	_ = e.Connect("")
	waitFor(t, e, "подключение", isOn)
	if err := e.SetRules([]model.Rule{{Action: model.Direct, Value: "geosite:no-such-list", Enabled: true}}); err == nil || !strings.Contains(err.Error(), "no-such-list") {
		t.Error("несуществующий список:", err)
	}
	if err := e.SetRules([]model.Rule{{Action: model.Direct, Value: "example.ru", Enabled: true}, {Action: model.Block, Value: "geosite:category-ads-all", Enabled: true}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "перезапуск с правилами", func(s Snapshot) bool {
		return isOn(s) && strings.Count(strings.Join(e.Logs(), "\n"), "VPN подключён") == 2
	})
}

// Полный конфиг с TUN и IPv6 должен приниматься самим Xray.
func TestFullConfigAccepted(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	key := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	tg, err := newEngine(t, dir, &fakeSystem{}).resolve(context.Background(), model.Server{ID: "a", Link: "vless://" + uuid + "@192.0.2.1:443?type=xhttp&security=reality&sni=example.com&pbk=" + key + "&sid=ab"})
	if err != nil {
		t.Fatal(err)
	}
	conf, err := xray.Main(xray.Options{Target: tg, Probe: xray.Probe{Port: 1080, Password: "x"}, Iface: "en0", TunName: "utun77", Routes: []string{"0.0.0.0/0", "::/0"},
		Rules: []model.Rule{{Action: model.Direct, Value: "10.0.0.0/8", Enabled: true}}, Settings: model.Default().Settings})
	if err != nil {
		t.Fatal(err)
	}
	if err := (xray.Runner{Dir: dir}).Test(conf); err != nil {
		t.Fatal(err)
	}
}

func TestConnectRefusesSecondVPN(t *testing.T) {
	sys := &fakeSystem{net: home, other: "utun9"}
	e := newEngine(t, "/nonexistent", sys)
	_, _, _ = e.AddLinks("vless://" + uuid + "@192.0.2.1:443?security=reality&sni=a.example&pbk=" + strings.Repeat("A", 43))
	if err := e.Connect(""); err == nil || !strings.Contains(err.Error(), "utun9") {
		t.Fatal(err)
	}
	if len(sys.calls) != 0 {
		t.Fatal("система изменена:", sys.calls)
	}
}

func TestResumeOnlyWithinSameBoot(t *testing.T) {
	for boot, want := range map[string]bool{"boot": true, "other": false} {
		sys := &fakeSystem{err: errors.New("нет сети")}
		e := newEngine(t, "/nonexistent", sys)
		_, _, _ = e.AddLinks("vless://" + uuid + "@192.0.2.1:443?security=reality&sni=a.example&pbk=" + strings.Repeat("A", 43))
		e.state.Active, e.state.BootID, e.state.PFToken = true, boot, "5"
		e.Resume()
		if got := e.Snapshot().Phase != Off; got != want {
			t.Errorf("загрузка %q: включён=%v, нужно %v", boot, got, want)
		}
	}
}

func TestStoreKeepsServerIDs(t *testing.T) {
	e := newEngine(t, "/nonexistent", &fakeSystem{net: home})
	e.state.Subscriptions = []model.Subscription{{ID: "s"}}
	e.storeLocked("s", []string{"a", "b"}, 0)
	id := e.state.Servers[1].ID
	e.state.SelectedID = id
	e.storeLocked("s", []string{"b", "c"}, 1)
	if len(e.state.Servers) != 2 || e.state.Servers[0].ID != id || e.state.SelectedID != id || e.state.Subscriptions[0].Error == "" {
		t.Fatalf("%+v", e.state)
	}
}

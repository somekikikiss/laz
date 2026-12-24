package engine

import (
	"crypto/sha256"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"laz/internal/dns"
	"laz/internal/model"
)

// Запросы программ доходят до DNS через настоящий туннель, а после отключения системный DNS возвращается.
func TestDNSProtection(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	var asked atomic.Int32
	resolver := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q, _ := io.ReadAll(r.Body)
		asked.Add(1)
		a := append([]byte(nil), q...)
		a[2], a[3], a[7] = 0x81, 0x80, 1
		_, _ = w.Write(append(a, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 192, 0, 2, 7))
	}))
	t.Cleanup(resolver.Close)
	l, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.LocalAddr().String()
	_ = l.Close()

	sys := &fakeSystem{net: home, route: "utun9"} // DNS пришёл от рабочего VPN
	sys.lookup = func(name string) { _, _ = dns.Exchange(t.Context(), "udp", addr, dns.QueryA(name)) }
	e := newEngine(t, dir, sys)
	e.cfg.DNSAddr, e.cfg.DoH = addr, []string{resolver.URL}
	_, _, _ = e.AddLinks(newServer(t, dir, "raw").link)
	_ = e.Connect("")
	waitFor(t, e, "подключение", isOn)
	if e.Snapshot().DNSOn {
		t.Fatal("защита включена без спроса")
	}
	s := e.Snapshot().Settings
	s.DNSProtect = true
	if err := e.SetSettings(s); err != nil {
		t.Fatal(err)
	}
	waitFor(t, e, "защита DNS", func(s Snapshot) bool { return s.DNSOn })
	if asked.Load() != 0 {
		t.Error("проверочный запрос ушёл наружу")
	}
	r, err := dns.Exchange(t.Context(), "udp", addr, dns.QueryA("site.example"))
	if a := dns.ParseA(r); err != nil || len(a) != 1 || a[0].String() != "192.0.2.7" {
		t.Fatal(a, err)
	}
	for _, name := range []string{"ya.ru", "wiki.corp", "host"} {
		_, _ = dns.Exchange(t.Context(), "udp", addr, dns.QueryA(name))
	}
	if n := asked.Load(); n != 1 {
		t.Errorf("через туннель ушло запросов: %d, нужен один", n)
	}
	_ = e.Disconnect()
	if e.Snapshot().DNSOn || !strings.Contains(strings.Join(sys.calls, " "), "dns+127.0.0.1 dns-") {
		t.Error("системный DNS не вернулся:", sys.calls)
	}
}

// Если запросы к нам не приходят, защита отменяется, а VPN продолжает работать.
func TestDNSProtectionRollsBack(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	sys := &fakeSystem{net: home}
	e := newEngine(t, dir, sys)
	e.cfg.DNSAddr = "127.0.0.1:0"
	e.state.Settings.DNSProtect = true
	_, _, _ = e.AddLinks(newServer(t, dir, "raw").link)
	_ = e.Connect("")
	waitFor(t, e, "отказ от защиты", func(s Snapshot) bool { return isOn(s) && s.DNSError != "" })
	if got := strings.Join(sys.calls, " "); got != "ks-on dns+127.0.0.1 dns-" {
		t.Error(got)
	}
}

// Счётчик должен совпадать с тем, что реально скачано, и не обнуляться при переподключении.
func TestTraffic(t *testing.T) {
	t.Parallel()
	dir := xrayDir(t)
	const size = 5_000_000
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write(make([]byte, size)) }))
	t.Cleanup(site.Close)
	e := newEngine(t, dir, &fakeSystem{net: home})
	_, _, _ = e.AddLinks(newServer(t, dir, "raw").link)
	_ = e.Connect("")
	for i := range uint64(2) {
		var client *http.Client
		// При перечитывании настроек фаза остаётся «подключён», а туннель на миг пропадает.
		waitFor(t, e, "подключение", func(s Snapshot) bool {
			e.mu.Lock()
			defer e.mu.Unlock()
			if e.tunnel == nil || s.Traffic.Down < i*size {
				return false
			}
			client = e.tunnel.client
			return true
		})
		resp, err := client.Get(site.URL)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
		want := (i + 1) * size
		waitFor(t, e, "счётчик", func(s Snapshot) bool { return s.Traffic.Down >= want })
		if d := e.Snapshot().Traffic; d.Down > want+want/20 || d.DirectDown != 0 {
			t.Errorf("скачано %d, посчитано %+v", want, d)
		}
		e.reload()
		time.Sleep(300 * time.Millisecond)
	}
}

func TestCheck(t *testing.T) {
	dir := xrayDir(t)
	sys := &fakeSystem{net: home}
	e := newEngine(t, dir, sys)
	e.state.Rules = []model.Rule{{Action: model.Block, Value: "192.0.2.0/24", Enabled: true}}
	e.state.Settings.BypassHosts = []string{"198.51.100.9"}
	check := func(text, route, reason string) {
		t.Helper()
		c, err := e.Check(t.Context(), text)
		if err != nil || c.Route != route || !strings.Contains(c.Reason, reason) {
			t.Errorf("%s: %+v %v", text, c, err)
		}
	}
	check("https://192.0.2.5/x", "block", "192.0.2.0/24")
	check("192.168.1.1", "direct", "локальной")
	check("77.88.55.242", "direct", "в России")
	check("140.82.121.3", "proxy", "не российский")
	check("198.51.100.9", "direct", "мимо VPN")
	sys.route = "utun4"
	check("31.184.224.154", "other", "utun4")
	for _, bad := range []string{"", "localhost", "geosite:steam", "10.0.0.0/8", "два слова"} {
		if _, err := e.Check(t.Context(), bad); err == nil {
			t.Errorf("%q принято", bad)
		}
	}
}

func TestGeoUpdate(t *testing.T) {
	dir := xrayDir(t)
	files := map[string][]byte{}
	for _, f := range geoFiles {
		b, err := os.ReadFile(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		files[f] = b
	}
	badSum := false
	src := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, sum := strings.CutSuffix(strings.TrimPrefix(r.URL.Path, "/"), ".sha256sum")
		if !sum {
			_, _ = w.Write(files[name])
			return
		}
		b := files[name]
		if badSum {
			b = nil
		}
		_, _ = fmt.Fprintf(w, "%x  %s\n", sha256.Sum256(b), name)
	}))
	defer src.Close()
	e := newEngine(t, dir, &fakeSystem{net: home})
	e.cfg.GeoDir, e.cfg.GeoURL = filepath.Join(t.TempDir(), "geo"), src.URL+"/"
	update := func(want string) {
		t.Helper()
		if err := e.StartGeoUpdate(t.Context()); err != nil {
			t.Fatal(err)
		}
		waitFor(t, e, "обновление", func(s Snapshot) bool { return !s.GeoBusy })
		if got := e.Snapshot().GeoError; (want == "") != (got == "") || !strings.Contains(got, want) {
			t.Fatalf("ошибка %q, ожидалась %q", got, want)
		}
	}
	update("") // те же списки
	if e.assets() != dir {
		t.Error("одинаковые списки скачаны заново")
	}
	original := files["geosite.dat"]
	files["geosite.dat"] = append(original[:len(original):len(original)], original...) // другой файл, тоже верный
	badSum = true
	update("контрольная сумма")
	badSum = false
	files["geosite.dat"] = []byte("мусор")
	update("прежние")
	if e.assets() != dir {
		t.Error("негодные списки установлены")
	}
	files["geosite.dat"] = append(original[:len(original):len(original)], original...)
	update("")
	if e.assets() != e.cfg.GeoDir {
		t.Error("новые списки не установлены")
	}
	if left, _ := filepath.Glob(filepath.Join(e.cfg.GeoDir, "new-*")); len(left) != 0 {
		t.Error("остались временные файлы:", left)
	}
	if err := e.SetRules([]model.Rule{{Action: model.Direct, Value: "geosite:steam", Enabled: true}}); err != nil {
		t.Error(err)
	}
}

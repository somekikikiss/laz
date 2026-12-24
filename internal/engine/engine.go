// Package engine держит VPN включённым: выбирает сервер, следит за связью и восстанавливает её.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"laz/internal/link"
	"laz/internal/model"
	"laz/internal/system"
	"laz/internal/xray"
)

type System interface {
	Network() (system.Network, error)
	OtherVPN(own string) string
	FreeTun() string
	AddBypass(host string, n system.Network) error
	DeleteBypass(host string, n system.Network)
	// dns — серверы сети с публичными адресами. Служба DNS в Windows и systemd-resolved обращаются
	// к ним через сетевую карту, минуя туннель, поэтому без разрешения имена перестали бы находиться.
	KillSwitchOn(token string, bypass, dns []string) (string, error)
	KillSwitchOff(token string) error
	KillSwitchActive() bool
	SetDNS(tun, ip string) (stop func(), err error)
	Lookup(ctx context.Context, name string)
	DNS() (servers, search []string)
	RouteIface(ip string) string
	IsTunnel(iface string) bool
}

type Phase string

const (
	Off          Phase = "off"
	Connecting   Phase = "connecting"
	On           Phase = "on"
	Reconnecting Phase = "reconnecting"
)

type Config struct {
	StatePath string
	BootID    string
	System    System
	Runner    xray.Runner
	Tun       bool // false — режим разработки: без TUN и root
	TunRoutes func(ipv6 bool) []string
	ProbeURLs []string
	Tick      time.Duration
	Health    time.Duration
	Guard     time.Duration // как часто проверять, что kill switch на месте
	DNSAddr   string        // где слушает защита DNS; пусто — недоступна
	DNSOnTun  bool          // настройка DNS живёт вместе с туннелем, и для нового туннеля её нужно ставить заново
	DoH       []string      // DNS-серверы, к которым ходим через туннель
	GeoDir    string        // папка для скачанных списков
	GeoURL    string
	Version   string
	TunFile   func() *os.File // готовый туннель от системы (Android); nil — Xray создаёт сам
}

type Engine struct {
	cfg Config

	mu      sync.Mutex
	state   model.State
	phase   Phase
	message string
	current string
	since   time.Time
	delays  map[string]int // мс; -1 — недоступен
	ks      bool
	cancel  context.CancelFunc
	stopped chan struct{}
	logs    []string

	tunnel   *tunnel
	traffic  Traffic
	protect  *protection // меняет только run
	dnsOn    bool
	dnsError string
	geoBusy  bool
	geoTried time.Time

	opMu       sync.Mutex    // по одному включению/выключению за раз
	restart    chan struct{} // настройки изменились, пересобрать конфиг
	netChanged chan struct{} // новая сессия: сеть могла смениться
	ksDNS      []string      // DNS-серверы, разрешённые в правилах kill switch
	subMu      sync.Mutex
}

func New(cfg Config) (*Engine, error) {
	st, err := model.Load(cfg.StatePath)
	if err != nil {
		return nil, err
	}
	if cfg.Tick == 0 {
		cfg.Tick = 3 * time.Second
	}
	if cfg.Health == 0 {
		cfg.Health = 20 * time.Second
	}
	if cfg.Guard == 0 {
		cfg.Guard = 30 * time.Second
	}
	e := &Engine{cfg: cfg, state: st, phase: Off, delays: map[string]int{}, restart: make(chan struct{}, 1), netChanged: make(chan struct{}, 1)}
	e.cfg.Runner.Log = e.logf
	return e, nil
}

// Resume возвращает VPN после падения демона. После перезагрузки компьютера только убирает следы.
func (e *Engine) Resume() {
	e.mu.Lock()
	active := e.state.Active && e.state.BootID == e.cfg.BootID && e.cfg.BootID != ""
	token := e.state.PFToken
	if e.state.BootID != e.cfg.BootID {
		token = ""
		e.state.PFToken = ""
	}
	e.mu.Unlock()
	if active {
		e.logf("демон перезапущен, возвращаю VPN")
		for range 3 { // сразу после падения система может быть ещё не готова
			err := e.Connect("")
			if err == nil {
				return
			}
			e.logf("не вышло: " + err.Error())
			time.Sleep(e.cfg.Tick / 3)
		}
	}
	_ = e.cfg.System.KillSwitchOff(token)
	e.mu.Lock()
	defer e.mu.Unlock()
	e.state.Active, e.state.PFToken = false, ""
	_ = e.saveLocked()
}

func (e *Engine) logf(s string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.logs = append(e.logs, time.Now().Format("15:04:05 ")+s)
	if n := len(e.logs) - 500; n > 0 {
		e.logs = slices.Delete(e.logs, 0, n)
	}
}

func (e *Engine) saveLocked() error { return model.Save(e.cfg.StatePath, e.state) }

func (e *Engine) setPhase(p Phase, msg string) {
	e.mu.Lock()
	changed := e.phase != p || e.message != msg
	if p == On && e.phase != On {
		e.since = time.Now()
	}
	e.phase, e.message = p, msg
	e.mu.Unlock()
	if changed && msg != "" {
		e.logf(msg)
	}
}

// Connect включает VPN или переключает его на другой сервер. Пустой id — выбранный ранее.
// При переключении kill switch не снимается.
func (e *Engine) Connect(id string) error {
	e.opMu.Lock()
	defer e.opMu.Unlock()

	e.mu.Lock()
	if id != "" {
		if e.serverLocked(id) == nil {
			e.mu.Unlock()
			return errors.New("сервер не найден")
		}
		e.state.SelectedID = id
	}
	if len(e.state.Servers) == 0 {
		e.mu.Unlock()
		return errors.New("сначала добавьте сервер")
	}
	if e.serverLocked(e.state.SelectedID) == nil {
		e.state.SelectedID = e.state.Servers[0].ID
	}
	running := e.cancel != nil
	e.mu.Unlock()

	if !running && e.cfg.Tun {
		if other := e.cfg.System.OtherVPN(""); other != "" {
			return fmt.Errorf("весь трафик уже забрал другой VPN (%s), например Happ. Сначала отключите его", other)
		}
	}
	e.halt()
	if !running {
		e.mu.Lock()
		e.traffic = Traffic{}
		e.mu.Unlock()
	}

	if err := e.applyKillSwitch(true); err != nil && running {
		// Прежняя защита ещё стоит, и прервать здесь значит оставить человека без VPN.
		e.logf("kill switch не обновился: " + err.Error())
	} else if err != nil {
		return fmt.Errorf("kill switch не включился: %w", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	e.mu.Lock()
	e.cancel, e.stopped = cancel, stopped
	e.state.Active, e.state.BootID = true, e.cfg.BootID
	err := e.saveLocked()
	e.mu.Unlock()
	e.setPhase(Connecting, "Подключаюсь")
	// Выбранный руками сервер пробуем первым, даже если включён автовыбор.
	go e.run(ctx, stopped, id != "")
	return err
}

func (e *Engine) Disconnect() error {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.halt()
	err := e.applyKillSwitch(false)
	e.mu.Lock()
	e.state.Active, e.current = false, ""
	if serr := e.saveLocked(); err == nil {
		err = serr
	}
	e.mu.Unlock()
	e.setPhase(Off, "")
	return err
}

// Shutdown гасит процессы, но оставляет отметку Active: после обновления демон вернёт VPN.
func (e *Engine) Shutdown() {
	e.opMu.Lock()
	defer e.opMu.Unlock()
	e.halt()
}

func (e *Engine) halt() {
	e.mu.Lock()
	cancel, stopped := e.cancel, e.stopped
	e.cancel, e.stopped = nil, nil
	e.mu.Unlock()
	if cancel != nil {
		cancel()
		<-stopped
	}
}

// applyKillSwitch приводит pf в соответствие с настройкой.
func (e *Engine) applyKillSwitch(vpnOn bool) error {
	if !e.cfg.Tun {
		return nil
	}
	e.mu.Lock()
	want := vpnOn && e.state.Settings.KillSwitch
	token, hosts, was := e.state.PFToken, slices.Clone(e.state.Settings.BypassHosts), e.ks
	e.mu.Unlock()
	old, kept, dns := token, false, e.publicDNS()
	var err error
	switch {
	case want:
		token, err = e.cfg.System.KillSwitchOn(token, hosts, dns)
		if err != nil && was {
			// Старые правила лучше, чем открытая сеть.
			token = old
			kept = e.cfg.System.KillSwitchActive()
		} else if err != nil {
			_ = e.cfg.System.KillSwitchOff(token)
			token = ""
		}
	case was || token != "":
		err = e.cfg.System.KillSwitchOff(token)
		token = ""
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.ks = want && (err == nil || kept)
	if err == nil {
		e.ksDNS = dns
	}
	e.state.PFToken = token
	if serr := e.saveLocked(); err == nil {
		err = serr
	}
	return err
}

// publicDNS возвращает DNS-серверы сети, которые не входят в локальную сеть: локальные разрешены и так.
func (e *Engine) publicDNS() (out []string) {
	servers, _ := e.cfg.System.DNS()
	for _, s := range servers {
		if a, err := netip.ParseAddr(s); err == nil && a.IsGlobalUnicast() && !a.IsPrivate() {
			out = append(out, a.Unmap().WithZone("").String())
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// guardKillSwitch возвращает правила, если их сбросила другая программа, и обновляет их после смены сети.
func (e *Engine) guardKillSwitch(ctx context.Context) {
	timer := time.NewTicker(e.cfg.Guard)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		case <-e.netChanged:
		}
		dns := e.publicDNS()
		e.mu.Lock()
		on, same := e.cfg.Tun && e.state.Settings.KillSwitch, slices.Equal(dns, e.ksDNS)
		e.mu.Unlock()
		if !on || same && e.cfg.System.KillSwitchActive() || !e.opMu.TryLock() {
			continue // opMu занят — kill switch и так сейчас меняют
		}
		if ctx.Err() == nil {
			e.logf("правила kill switch устарели или сброшены, ставлю заново")
			if err := e.applyKillSwitch(true); err != nil {
				e.logf("kill switch не включился: " + err.Error())
			}
		}
		e.opMu.Unlock()
	}
}

func (e *Engine) serverLocked(id string) *model.Server {
	for i := range e.state.Servers {
		if e.state.Servers[i].ID == id {
			return &e.state.Servers[i]
		}
	}
	return nil
}

func sleep(ctx context.Context, d time.Duration) bool {
	select {
	case <-ctx.Done():
		return false
	case <-time.After(d):
		return true
	}
}

func (e *Engine) run(ctx context.Context, stopped chan struct{}, manual bool) {
	defer close(stopped)
	defer e.stopDNS()
	var wg sync.WaitGroup
	defer wg.Wait()
	wg.Go(func() { e.countTraffic(ctx) })
	wg.Go(func() { e.guardKillSwitch(ctx) })
	backoff := time.Second
	choose := !manual
	for ctx.Err() == nil {
		n, err := e.cfg.System.Network()
		if err != nil {
			e.setPhase(Reconnecting, "Жду сеть")
			if !sleep(ctx, e.cfg.Tick) {
				return
			}
			continue
		}
		if choose {
			e.autoSelect(ctx, n)
		}
		if ctx.Err() != nil {
			return
		}
		began := time.Now()
		err = e.session(ctx, n)
		if ctx.Err() != nil {
			return
		}
		if errors.Is(err, errReload) {
			choose = false
			continue
		}
		e.setPhase(Reconnecting, err.Error())
		// Смена сети — не вина сервера, остаёмся на нём.
		choose = !errors.Is(err, errNetwork)
		if time.Since(began) > time.Minute || !choose {
			backoff = time.Second
		}
		if !sleep(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, 30*time.Second)
	}
}

var (
	errReload  = errors.New("настройки изменились")
	errNetwork = errors.New("Сеть изменилась, переподключаюсь")
)

// session поднимает один экземпляр Xray и работает, пока с ним всё хорошо.
func (e *Engine) session(ctx context.Context, n system.Network) error {
	e.mu.Lock()
	srv := e.serverLocked(e.state.SelectedID)
	if srv == nil {
		e.mu.Unlock()
		return errors.New("Нет выбранного сервера")
	}
	server := *srv
	settings, rules := e.state.Settings, slices.Clone(e.state.Rules)
	settings.BypassHosts = slices.Clone(settings.BypassHosts)
	e.current = server.ID
	e.mu.Unlock()
	select { // настройки уже прочитаны, старый сигнал не нужен
	case <-e.restart:
	default:
	}

	target, err := e.resolve(ctx, server)
	if err != nil {
		return err
	}
	probe, err := xray.NewProbe()
	if err != nil {
		return err
	}
	opts := xray.Options{Target: target, Probe: probe, Iface: n.Iface, Rules: rules, Settings: settings}
	if e.cfg.Tun {
		opts.TunName = e.cfg.System.FreeTun()
		if e.cfg.TunRoutes != nil {
			opts.Routes = e.cfg.TunRoutes(n.IPv6)
		}
		for _, h := range settings.BypassHosts {
			if err := e.cfg.System.AddBypass(h, n); err != nil {
				e.logf("маршрут в обход VPN для " + h + ": " + err.Error())
			}
			defer e.cfg.System.DeleteBypass(h, n)
		}
	}
	conf, err := xray.Main(opts)
	if err != nil {
		return err
	}
	select {
	case e.netChanged <- struct{}{}:
	default:
	}
	runner := e.runner()
	if e.cfg.TunFile != nil {
		if runner.TunFD = e.cfg.TunFile(); runner.TunFD == nil {
			return errors.New("Туннель закрыт системой")
		}
	}
	proc, err := runner.Start(conf, probe)
	if err != nil {
		return err
	}
	defer proc.Stop()

	if err := e.check(ctx, probe, server.ID); err != nil {
		e.setDelay(server.ID, -1)
		return errors.New("Сервер не отвечает")
	}
	e.setTunnel(&tunnel{name: opts.TunName, client: probe.Client(), stats: probe.Stats()})
	defer e.setTunnel(nil)
	e.setPhase(On, "")
	e.logf("VPN подключён")
	e.syncDNS(ctx, opts.TunName, rules, settings)

	tick := time.NewTicker(e.cfg.Tick)
	defer tick.Stop()
	lastTick, lastCheck, fails := time.Now(), time.Now(), 0
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-e.restart:
			return errReload
		case <-proc.Done():
			return errors.New("Xray завершился, перезапускаю")
		case <-tick.C:
		}
		// Round убирает монотонные часы: во сне они стоят, а обычные идут.
		now := time.Now()
		slept := now.Round(0).Sub(lastTick.Round(0)) > e.cfg.Tick+15*time.Second
		lastTick = now
		cur, err := e.cfg.System.Network()
		if err != nil || cur != n {
			return errNetwork
		}
		if !slept && fails == 0 && now.Sub(lastCheck) < e.cfg.Health {
			continue
		}
		lastCheck = now
		if err := e.check(ctx, probe, server.ID); err != nil {
			if fails++; fails >= 3 {
				e.setDelay(server.ID, -1)
				return errors.New("Сервер перестал отвечать")
			}
			continue
		}
		fails = 0
	}
}

func (e *Engine) setDelay(id string, ms int) {
	e.mu.Lock()
	e.delays[id] = ms
	e.mu.Unlock()
}

func (e *Engine) check(ctx context.Context, p xray.Probe, id string) error {
	d, err := e.measure(ctx, p, "")
	if err == nil {
		e.setDelay(id, int(d.Milliseconds()))
	}
	return err
}

// measure пробует адреса по очереди: один сайт может лежать сам по себе.
func (e *Engine) measure(ctx context.Context, p xray.Probe, user string) (d time.Duration, err error) {
	for _, u := range e.cfg.ProbeURLs {
		c, cancel := context.WithTimeout(ctx, 5*time.Second)
		d, err = p.Delay(c, user, u)
		cancel()
		if err == nil {
			return d, nil
		}
	}
	return 0, err
}

func (e *Engine) resolve(ctx context.Context, s model.Server) (xray.Target, error) {
	l, err := link.Parse(s.Link)
	if err != nil {
		return xray.Target{}, err
	}
	t := xray.Target{ID: s.ID, Link: l, IP: l.Host}
	if _, err := netip.ParseAddr(l.Host); err == nil {
		return t, nil
	}
	c, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	ips, err := net.DefaultResolver.LookupNetIP(c, "ip4", l.Host)
	if err != nil || len(ips) == 0 {
		// Системный DNS может быть недоступен из-за kill switch: спрашиваем сами,
		// трафик демона в нём разрешён.
		servers, _ := e.cfg.System.DNS()
		for _, server := range append(servers, "77.88.8.8") {
			r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, network, net.JoinHostPort(server, "53"))
			}}
			if ips, err = r.LookupNetIP(c, "ip4", l.Host); err == nil && len(ips) > 0 {
				break
			}
		}
	}
	if err != nil || len(ips) == 0 {
		return t, errors.New("Не удалось узнать IP сервера")
	}
	t.IP = ips[0].Unmap().String()
	return t, nil
}

// Ping замеряет задержку всех серверов.
func (e *Engine) Ping(ctx context.Context) error {
	n, err := e.cfg.System.Network()
	if err != nil {
		return err
	}
	return e.ping(ctx, n)
}

func (e *Engine) ping(ctx context.Context, n system.Network) error {
	e.mu.Lock()
	servers := slices.Clone(e.state.Servers)
	e.mu.Unlock()
	if len(servers) == 0 {
		return errors.New("нет серверов")
	}
	slots := make(chan struct{}, 8)
	results := make([]int, len(servers))
	targets := make([]xray.Target, len(servers))
	var wg sync.WaitGroup
	for i, s := range servers {
		results[i] = -1
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if t, err := e.resolve(ctx, s); err == nil {
				targets[i] = t
			}
		})
	}
	wg.Wait()
	usable := slices.DeleteFunc(slices.Clone(targets), func(t xray.Target) bool { return t.Link == nil || t.IP == "" })
	if len(usable) > 0 {
		probe, err := xray.NewProbe()
		if err != nil {
			return err
		}
		conf, err := xray.Prober(probe, usable, n.Iface)
		if err != nil {
			return err
		}
		proc, err := e.runner().Start(conf, probe)
		if err != nil {
			// Один сервер, который Xray не понимает, не должен мешать остальным.
			if usable = e.accepted(ctx, probe, usable, n.Iface); len(usable) == 0 {
				return err
			}
			if conf, err = xray.Prober(probe, usable, n.Iface); err != nil {
				return err
			}
			if proc, err = e.runner().Start(conf, probe); err != nil {
				return err
			}
		}
		defer proc.Stop()
		for i, t := range targets {
			if t.Link == nil || !slices.ContainsFunc(usable, func(u xray.Target) bool { return u.ID == t.ID }) {
				continue
			}
			wg.Go(func() {
				slots <- struct{}{}
				defer func() { <-slots }()
				if d, err := e.measure(ctx, probe, t.ID); err == nil {
					results[i] = int(d.Milliseconds())
				}
			})
		}
		wg.Wait()
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, s := range servers {
		e.delays[s.ID] = results[i]
	}
	return nil
}

// accepted оставляет серверы, чьи настройки Xray принимает.
func (e *Engine) accepted(ctx context.Context, p xray.Probe, all []xray.Target, iface string) (good []xray.Target) {
	ok := make([]bool, len(all))
	slots := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for i, t := range all {
		wg.Go(func() {
			slots <- struct{}{}
			defer func() { <-slots }()
			if ctx.Err() != nil {
				return
			}
			conf, err := xray.Prober(p, []xray.Target{t}, iface)
			ok[i] = err == nil && e.runner().Test(conf) == nil
		})
	}
	wg.Wait()
	for i, t := range all {
		if ok[i] {
			good = append(good, t)
		}
	}
	return good
}

// autoSelect переходит на самый быстрый живой сервер, если автовыбор включён.
func (e *Engine) autoSelect(ctx context.Context, n system.Network) {
	e.mu.Lock()
	skip := !e.state.Settings.AutoSelect || len(e.state.Servers) < 2
	e.mu.Unlock()
	if skip {
		return
	}
	if err := e.ping(ctx, n); err != nil {
		if ctx.Err() == nil {
			e.logf("автовыбор: " + err.Error())
		}
		return
	}
	e.mu.Lock()
	best, bestMS := "", 0
	for _, s := range e.state.Servers {
		if d := e.delays[s.ID]; d > 0 && (best == "" || d < bestMS) {
			best, bestMS = s.ID, d
		}
	}
	changed := best != "" && best != e.state.SelectedID
	if changed {
		e.state.SelectedID = best
		_ = e.saveLocked()
	}
	e.mu.Unlock()
	if changed {
		e.logf(fmt.Sprintf("автовыбор: перехожу на сервер с задержкой %d мс", bestMS))
	}
}

func (e *Engine) reload() {
	select {
	case e.restart <- struct{}{}:
	default:
	}
}

// --- Снимок для окна и CLI. Ключей и полных адресов подписок в нём нет. ---

type ServerView struct {
	ID        string `json:"id"`
	SubID     string `json:"sub_id"`
	Name      string `json:"name"`
	Address   string `json:"address"`
	Transport string `json:"transport"`
	DelayMS   int    `json:"delay_ms"` // 0 — не проверялся, -1 — недоступен
}

type SubView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Host      string    `json:"host"`
	UpdatedAt time.Time `json:"updated_at"`
	Error     string    `json:"error"`
}

type Snapshot struct {
	Phase         Phase          `json:"phase"`
	Message       string         `json:"message"`
	SelectedID    string         `json:"selected_id"`
	CurrentID     string         `json:"current_id"`
	Since         int64          `json:"since"`
	KillSwitchOn  bool           `json:"kill_switch_on"`
	Servers       []ServerView   `json:"servers"`
	Subscriptions []SubView      `json:"subscriptions"`
	Rules         []model.Rule   `json:"rules"`
	Settings      model.Settings `json:"settings"`
	Version       string         `json:"version"`
	Traffic       Traffic        `json:"traffic"`
	DNSOn         bool           `json:"dns_on"`
	DNSError      string         `json:"dns_error"`
	GeoCheckedAt  int64          `json:"geo_checked_at"` // 0 — списки из сборки
	GeoError      string         `json:"geo_error"`
	GeoBusy       bool           `json:"geo_busy"`
}

func (e *Engine) Snapshot() Snapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	s := Snapshot{
		Phase: e.phase, Message: e.message, SelectedID: e.state.SelectedID, CurrentID: e.current,
		KillSwitchOn: e.ks, Servers: []ServerView{}, Subscriptions: []SubView{},
		Rules: append([]model.Rule{}, e.state.Rules...), Settings: e.state.Settings,
		Version: e.cfg.Version, Traffic: e.traffic, DNSOn: e.dnsOn, DNSError: e.dnsError,
		GeoError: e.state.GeoError, GeoBusy: e.geoBusy,
	}
	if !e.state.GeoCheckedAt.IsZero() {
		s.GeoCheckedAt = e.state.GeoCheckedAt.Unix()
	}
	s.Settings.BypassHosts = append([]string{}, s.Settings.BypassHosts...)
	if e.phase == On {
		s.Since = e.since.Unix()
	}
	for _, srv := range e.state.Servers {
		v := ServerView{ID: srv.ID, SubID: srv.SubID, Name: "Повреждённая ссылка", DelayMS: e.delays[srv.ID]}
		if l, err := link.Parse(srv.Link); err == nil {
			v.Name, v.Address = l.Name, net.JoinHostPort(l.Host, fmt.Sprint(l.Port))
			v.Transport = strings.ToUpper(l.Network) + " · " + strings.ToUpper(l.Security)
			if strings.Contains(l.Flow, "vision") {
				v.Transport = "Vision · " + strings.ToUpper(l.Security)
			}
		}
		s.Servers = append(s.Servers, v)
	}
	for _, sub := range e.state.Subscriptions {
		s.Subscriptions = append(s.Subscriptions, SubView{sub.ID, sub.Name, subHost(sub.URL), sub.UpdatedAt, sub.Error})
	}
	return s
}

func (e *Engine) Logs() []string {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]string{}, e.logs...)
}

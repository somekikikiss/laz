// laz — VPN-клиент: демон и команды управления им.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"laz/internal/engine"
	"laz/internal/ipc"
	"laz/internal/model"
	"laz/internal/system"
	"laz/internal/update"
	"laz/internal/xray"
)

const groupID = 4499 // группа Xray и демона, по ней их пропускает kill switch

// Подставляет scripts/build.sh.
var (
	version   = "dev"
	updateKey string // открытый ключ, которым проверяются обновления службы
)

const usage = `laz — управление VPN

  laz status              состояние и список серверов
  laz up [id]             подключиться
  laz down                отключиться
  laz add < файл          добавить ссылки vless:// (через stdin, чтобы ключи не попали в историю)
  laz sub-add < файл      добавить подписку https://
  laz sub-update          обновить подписки
  laz ping                замерить задержку
  laz rule ДЕЙСТВИЕ ЧТО   добавить правило: proxy, direct или block; например laz rule direct example.ru
  laz bypass IP           адрес мимо туннеля и kill switch
  laz check САЙТ          каким путём пойдёт сайт
  laz dns on|off          защита DNS
  laz geo-update          обновить списки российских сайтов
  laz version             версия
  laz update ПАПКА        обновить службу подписанной сборкой
  laz logs                журнал
`

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "Ошибка:", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		fmt.Print(usage)
		return nil
	}
	if args[0] == "daemon" {
		return runDaemon(args[1:])
	}
	if args[0] == "version" {
		fmt.Println(version)
		return nil
	}
	socket := defaultSocket
	if s := os.Getenv("LAZ_SOCKET"); s != "" {
		socket = s
	}
	if args[0] == "rpc" { // для окна: запрос и ответ по строке JSON
		return ipc.Bridge(socket, os.Stdin, os.Stdout)
	}
	if handled, err := platformCommand(args); handled {
		return err
	}
	call := func(r ipc.Request) (ipc.Response, error) { return ipc.Call(socket, r) }
	arg := func(i int) string {
		if len(args) > i {
			return args[i]
		}
		return ""
	}
	req := ipc.Request{Cmd: args[0]}
	switch args[0] {
	case "status", "ping", "sub-update", "geo-update", "logs":
	case "check":
		req.Text = arg(1)
	case "update":
		dir, err := filepath.Abs(arg(1))
		if err != nil {
			return err
		}
		req.Text = dir
	case "up":
		req.Cmd, req.ID = "connect", arg(1)
	case "down":
		req.Cmd = "disconnect"
	case "add", "sub-add":
		b, err := io.ReadAll(io.LimitReader(os.Stdin, 4<<20))
		if err != nil {
			return err
		}
		req.Text = string(b)
	case "rule", "bypass", "dns":
		cur, err := call(ipc.Request{Cmd: "status"})
		if err != nil {
			return err
		}
		switch args[0] {
		case "dns":
			if arg(1) != "on" && arg(1) != "off" {
				return errors.New("нужно: laz dns on|off")
			}
			s := cur.Status.Settings
			s.DNSProtect = arg(1) == "on"
			req = ipc.Request{Cmd: "settings", Settings: &s}
		case "rule":
			if len(args) != 3 {
				return errors.New("нужно: laz rule proxy|direct|block домен-или-IP")
			}
			rule, err := model.NormalizeRule(model.Rule{Action: model.Action(args[1]), Value: args[2], Enabled: true})
			if err != nil {
				return err
			}
			req = ipc.Request{Cmd: "rules", Rules: append(cur.Status.Rules, rule)}
		case "bypass":
			s := cur.Status.Settings
			s.BypassHosts = append(s.BypassHosts, arg(1))
			req = ipc.Request{Cmd: "settings", Settings: &s}
		}
	default:
		fmt.Print(usage)
		return fmt.Errorf("неизвестная команда %q", args[0])
	}
	resp, err := call(req)
	if err != nil {
		return err
	}
	if resp.Info != "" {
		fmt.Println(resp.Info)
	}
	if args[0] == "logs" {
		for _, l := range resp.Logs {
			fmt.Println(l)
		}
		return nil
	}
	if c := resp.Check; c != nil {
		names := map[string]string{"proxy": "через VPN", "direct": "напрямую", "block": "заблокирован", "other": "через другой VPN"}
		fmt.Printf("%s: %s — %s\n", c.Host, names[c.Route], c.Reason)
		return nil
	}
	if resp.Status == nil {
		fmt.Println("Готово, служба перезапускается")
		return nil
	}
	printStatus(resp.Status)
	return nil
}

func printStatus(s *engine.Snapshot) {
	names := map[engine.Phase]string{engine.Off: "отключён", engine.Connecting: "подключается", engine.On: "подключён", engine.Reconnecting: "восстанавливает связь"}
	fmt.Print("VPN ", names[s.Phase])
	if s.Message != "" {
		fmt.Print(" (", s.Message, ")")
	}
	if s.KillSwitchOn {
		fmt.Print(", kill switch включён")
	}
	if s.DNSOn {
		fmt.Print(", DNS защищён")
	}
	fmt.Println()
	if t := s.Traffic; s.Phase != engine.Off {
		fmt.Printf("Трафик: принято %.1f МБ, отправлено %.1f МБ\n", float64(t.Down)/1e6, float64(t.Up)/1e6)
	}
	if s.DNSError != "" {
		fmt.Println("Защита DNS:", s.DNSError)
	}
	for _, v := range s.Servers {
		mark, delay := " ", ""
		if v.ID == s.SelectedID {
			mark = "*"
		}
		if v.DelayMS > 0 {
			delay = fmt.Sprintf("%d мс", v.DelayMS)
		} else if v.DelayMS < 0 {
			delay = "недоступен"
		}
		fmt.Printf("%s %s  %s  %s  %s\n", mark, v.ID, v.Name, v.Transport, delay)
	}
}

// devSystem — режим разработки: настоящая сеть, но без изменений в системе.
type devSystem struct{ engine.System }

func (devSystem) OtherVPN(string) string                                  { return "" }
func (devSystem) AddBypass(string, system.Network) error                  { return nil }
func (devSystem) DeleteBypass(string, system.Network)                     {}
func (devSystem) KillSwitchOn(string, []string, []string) (string, error) { return "", nil }
func (devSystem) KillSwitchOff(string) error                              { return nil }
func (devSystem) SetDNS(string, string) (func(), error)                   { return func() {}, nil }

// daemon работает до отмены ctx. updated — служба остановилась, чтобы запустилась новая версия.
func daemon(ctx context.Context, args []string) (updated bool, err error) {
	fs := flag.NewFlagSet("daemon", flag.ContinueOnError)
	dir := fs.String("dir", defaultDir, "папка состояния")
	bin := fs.String("bin", defaultBin, "папка с xray, geoip.dat и geosite.dat")
	socket := fs.String("socket", defaultSocket, "сокет управления")
	user := fs.String("user", currentUser(), "пользователь, которому доступно управление: uid, в Windows — SID")
	fs.StringVar(user, "uid", *user, "то же, что user") // так службу запускают прежние установки
	dev := fs.Bool("dev", false, "без TUN, маршрутов и kill switch, root не нужен")
	if err := fs.Parse(args); err != nil {
		return false, err
	}
	cfg := engine.Config{
		StatePath: filepath.Join(*dir, "state.json"),
		BootID:    system.BootID(),
		Runner:    xray.Runner{Dir: *bin},
		ProbeURLs: []string{"https://www.gstatic.com/generate_204", "https://cp.cloudflare.com/generate_204"},
		DoH:       []string{"https://1.1.1.1/dns-query", "https://8.8.8.8/dns-query"},
		GeoDir:    filepath.Join(*dir, "geo"),
		GeoURL:    "https://github.com/Loyalsoldier/v2ray-rules-dat/releases/latest/download/",
		Version:   version,
	}
	if *dev {
		cfg.System = devSystem{system.New(0, *bin)}
	} else {
		sys, err := privileged(*bin)
		if err != nil {
			return false, err
		}
		cfg.System, cfg.Tun, cfg.TunRoutes, cfg.DNSAddr, cfg.DNSOnTun = sys, true, system.TunRoutes, system.DNSListen, system.DNSOnTun
		cfg.Runner.GID = runnerGID
	}
	umask()
	if err := os.MkdirAll(*dir, 0o755); err != nil {
		return false, err
	}
	e, err := engine.New(cfg)
	if err != nil {
		return false, err
	}
	l, err := ipc.Listen(*socket, *user)
	if err != nil {
		return false, err
	}
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	e.Resume()
	go updates(ctx, e)
	var restarting atomic.Bool
	up := &update.Updater{Dir: *bin, Version: version, Key: updateKey}
	err = ipc.Serve(ctx, l, e, func(dir string) error {
		if err := up.Install(dir); err != nil {
			return err
		}
		// Даём ответу уйти и завершаемся: система запустит новую версию, а она вернёт VPN.
		restarting.Store(true)
		time.AfterFunc(300*time.Millisecond, stop)
		return nil
	})
	e.Shutdown()
	return restarting.Load(), err
}

// updates обновляет подписки и списки сайтов по расписанию.
func updates(ctx context.Context, e *engine.Engine) {
	t := time.NewTicker(10 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if s := e.Snapshot(); s.Settings.SubHours > 0 && s.Phase == engine.On {
			_ = e.UpdateSubscriptions(ctx, time.Duration(s.Settings.SubHours)*time.Hour)
		}
		e.AutoGeoUpdate(ctx)
	}
}

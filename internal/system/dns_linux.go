//go:build !android

package system

import (
	"context"
	"os"
	"os/exec"
	"strings"
)

// DNSListen — адрес туннеля: systemd-resolved отправляет запросы интерфейса через него самого.
const DNSListen = "10.255.77.1:53"

// DNSOnTun — настройка DNS привязана к туннелю и исчезает вместе с ним.
const DNSOnTun = true

// SetDNS просит systemd-resolved отправлять все запросы на ip. Настройка привязана к туннелю
// и исчезает вместе с ним, даже если служба упадёт.
func (Linux) SetDNS(tun, ip string) (stop func(), err error) {
	if _, err := exec.LookPath("resolvectl"); err != nil {
		return nil, errNoResolved
	}
	stop = func() { _, _ = run("", "resolvectl", "revert", tun) }
	for _, args := range [][]string{{"dns", tun, ip}, {"domain", tun, "~."}, {"default-route", tun, "yes"}} {
		if _, err := run("", "resolvectl", args...); err != nil {
			stop()
			return nil, err
		}
	}
	return stop, nil
}

// Lookup спрашивает имя так же, как это делают обычные программы.
func (Linux) Lookup(ctx context.Context, name string) {
	_ = exec.CommandContext(ctx, "getent", "ahostsv4", name).Run()
}

// DNS возвращает DNS-серверы и домены поиска, полученные от сети, а не адрес самого systemd-resolved.
func (Linux) DNS() (servers, search []string) {
	for _, path := range []string{"/run/systemd/resolve/resolv.conf", "/etc/resolv.conf"} {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		if servers, search = parseResolvConf(string(b)); len(servers) > 0 {
			return servers, search
		}
	}
	return nil, nil
}

func parseResolvConf(text string) (servers, search []string) {
	for line := range strings.Lines(text) {
		f := strings.Fields(line)
		if len(f) < 2 {
			continue
		}
		switch f[0] {
		case "nameserver":
			if validServer(f[1]) && f[1]+":53" != DNSListen {
				servers = append(servers, f[1])
			}
		case "search":
			for _, s := range f[1:] {
				if s = strings.ToLower(strings.Trim(s, ".")); s != "" {
					search = append(search, s)
				}
			}
		}
	}
	return servers, search
}

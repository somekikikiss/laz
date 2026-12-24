package system

import (
	"context"
	"errors"
	"io"
	"net/netip"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// DNSListen — адрес, на котором работает защита DNS.
const DNSListen = "127.0.0.1:53"

// DNSOnTun — настройка DNS привязана к туннелю и исчезает вместе с ним.
const DNSOnTun = false

const dnsKey = "State:/Network/Service/local.laz.dns/DNS"

// SetDNS просит macOS отправлять запросы DNS на ip. Настройки Wi-Fi и рабочего VPN не меняются:
// запись отдельная и временная, macOS сама уберёт её, если демон упадёт.
func (MacOS) SetDNS(_, ip string) (stop func(), err error) {
	cmd := exec.Command("/usr/sbin/scutil")
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	stop = func() {
		_ = in.Close() // scutil завершится, и запись исчезнет
		done := make(chan struct{})
		go func() { _ = cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			_ = cmd.Process.Kill()
			<-done
		}
	}
	_, err = io.WriteString(in, "d.init\n"+
		"d.add ServerAddresses * "+ip+"\n"+
		"d.add SupplementalMatchDomains * \"\"\n"+
		"d.add SupplementalMatchDomainsNoSearch # 1\n"+
		"add "+dnsKey+" temporary\n")
	if err != nil {
		stop()
		return nil, err
	}
	for range 30 {
		if out, err := run("", "/usr/sbin/scutil", "--dns"); err == nil && strings.Contains(out, ": "+ip+"\n") {
			return stop, nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	stop()
	return nil, errors.New("macOS не приняла настройку DNS")
}

// Lookup спрашивает имя так же, как это делают обычные программы.
func (MacOS) Lookup(ctx context.Context, name string) {
	_ = exec.CommandContext(ctx, "/usr/bin/dscacheutil", "-q", "host", "-a", "name", name).Run()
}

var dnsItemRe = regexp.MustCompile(`^\d+ : (\S+)$`)

// DNS возвращает DNS-серверы и домены поиска, которые система получила от Wi-Fi или рабочего VPN.
func (MacOS) DNS() (servers, search []string) {
	out, err := run("show State:/Network/Global/DNS\nquit\n", "/usr/sbin/scutil")
	if err != nil {
		return nil, nil
	}
	return parseDNS(out)
}

func parseDNS(out string) (servers, search []string) {
	var key string
	for line := range strings.Lines(out) {
		line = strings.TrimSpace(line)
		if m := dnsItemRe.FindStringSubmatch(line); m != nil {
			switch key {
			case "ServerAddresses":
				if a, err := netip.ParseAddr(m[1]); err == nil && !a.IsLoopback() {
					servers = append(servers, m[1])
				}
			case "SearchDomains":
				search = append(search, strings.ToLower(strings.Trim(m[1], ".")))
			}
		} else if k, _, ok := strings.Cut(line, " : "); ok {
			key = k
		}
	}
	return servers, search
}

// RouteIface возвращает интерфейс, через который macOS отправит пакет на этот адрес.
func (MacOS) RouteIface(ip string) string {
	out, err := run("", "/sbin/route", "-n", "get", ip)
	if err != nil {
		return ""
	}
	for line := range strings.Lines(out) {
		if v, ok := strings.CutPrefix(strings.TrimSpace(line), "interface: "); ok {
			return v
		}
	}
	return ""
}

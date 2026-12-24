//go:build !android

package system

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"slices"
	"strings"
)

// Linux меняет маршруты через ip, kill switch — через nftables.
type Linux struct{ GID int }

// New возвращает систему, на которой запущена служба.
func New(gid int, _ string) *Linux { return &Linux{GID: gid} }

// TunRoutes — маршруты, которые Xray направляет в туннель. Две половины вместо одного маршрута
// по умолчанию: они точнее и выигрывают у системного при любой его метрике.
func TunRoutes(ipv6 bool) []string {
	r := []string{"0.0.0.0/1", "128.0.0.0/1"}
	if ipv6 {
		r = append(r, "::/1", "8000::/1")
	}
	return r
}

type linuxRoute struct {
	Dst     string `json:"dst"`
	Gateway string `json:"gateway"`
	Dev     string `json:"dev"`
	Metric  int    `json:"metric"`
}

func parseRoutes(out string) (r []linuxRoute) {
	_ = json.Unmarshal([]byte(out), &r)
	return r
}

// isTunnel узнаёт виртуальный интерфейс другого VPN: TUN, WireGuard или PPP.
func isTunnel(dev string) bool {
	if _, err := os.Stat("/sys/class/net/" + dev + "/tun_flags"); err == nil {
		return true
	}
	b, _ := os.ReadFile("/sys/class/net/" + dev + "/uevent")
	return strings.Contains(string(b), "DEVTYPE=wireguard") || strings.HasPrefix(dev, "ppp")
}

func (Linux) Network() (Network, error) {
	out, err := run("", "ip", "-j", "-4", "route", "show", "default")
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	routes := slices.DeleteFunc(parseRoutes(out), func(r linuxRoute) bool { return r.Dev == "" || isTunnel(r.Dev) })
	if len(routes) == 0 {
		return Network{}, ErrNoNetwork
	}
	best := slices.MinFunc(routes, func(a, b linuxRoute) int { return a.Metric - b.Metric })
	n := Network{Iface: best.Dev, Gateway: best.Gateway}
	ifc, err := net.InterfaceByName(n.Iface)
	if err != nil || ifc.Flags&net.FlagUp == 0 {
		return Network{}, ErrNoNetwork
	}
	addrs, _ := ifc.Addrs()
	addAddrs(&n, addrs)
	if n.Addr == "" {
		return Network{}, ErrNoNetwork
	}
	return n, nil
}

// OtherVPN возвращает чужой туннель, который уже забрал весь трафик. Смотрим все таблицы:
// WireGuard держит свой маршрут по умолчанию в отдельной.
func (Linux) OtherVPN(own string) string {
	out, err := run("", "ip", "-j", "-4", "route", "show", "table", "all")
	if err != nil {
		return ""
	}
	for _, r := range parseRoutes(out) {
		if (r.Dst == "default" || r.Dst == "0.0.0.0/1" || r.Dst == "128.0.0.0/1") && r.Dev != own && r.Dev != "" && isTunnel(r.Dev) {
			return r.Dev
		}
	}
	return ""
}

func (Linux) FreeTun() string {
	for i := range 100 {
		name := fmt.Sprintf("laz%d", i)
		if _, err := net.InterfaceByName(name); err != nil {
			return name
		}
	}
	return "laz0"
}

func bypassRoute(verb, host string, n Network) []string {
	args := []string{"route", verb, host + "/32"}
	if n.Gateway != "" {
		args = append(args, "via", n.Gateway)
	}
	return append(args, "dev", n.Iface)
}

func (Linux) AddBypass(host string, n Network) error {
	_, err := run("", "ip", bypassRoute("replace", host, n)...)
	return err
}

func (Linux) DeleteBypass(host string, n Network) {
	_, _ = run("", "ip", bypassRoute("del", host, n)...)
}

// KillSwitchOn загружает таблицу nftables целиком, одной операцией. Чужие правила не меняются.
func (l Linux) KillSwitchOn(_ string, bypass, dns []string) (string, error) {
	if _, err := run(KillSwitchRules(l.GID, bypass, dns), "nft", "-f", "-"); err != nil {
		return "", err
	}
	return "nft", nil
}

func (Linux) KillSwitchOff(string) error {
	// add нужен, чтобы delete не падал, когда таблицы нет.
	_, err := run("add table inet laz\ndelete table inet laz\n", "nft", "-f", "-")
	return err
}

// KillSwitchRules запрещает всё, что не разрешено явно. Цепочка forward нужна для контейнеров
// и виртуальных машин: их трафик не проходит через output.
func KillSwitchRules(gid int, bypass, dns []string) string {
	common := `		oifname "lo" accept
		oifname "laz*" accept
		oifname "tun*" accept
		oifname "tap*" accept
		oifname "wg*" accept
		oifname "ppp*" accept
		ip daddr { 10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16, 169.254.0.0/16, 224.0.0.0/4, 255.255.255.255 } accept
		ip6 daddr { fe80::/10, ff00::/8 } accept
`
	if len(bypass) > 0 {
		common += "		ip daddr { " + strings.Join(bypass, ", ") + " } accept\n"
	}
	names := ""
	for _, ip := range dns {
		family := "ip"
		if strings.Contains(ip, ":") {
			family = "ip6"
		}
		names += fmt.Sprintf("		%s daddr %s meta l4proto { tcp, udp } th dport 53 accept\n", family, ip)
	}
	return fmt.Sprintf(`add table inet laz
delete table inet laz
table inet laz {
	chain output {
		type filter hook output priority filter; policy drop;
		meta skgid %d accept
		udp sport 68 udp dport 67 accept
%s%s	}
	chain forward {
		type filter hook forward priority filter; policy drop;
%s	}
}
`, gid, names, common, common)
}

func BootID() string {
	b, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// RouteIface возвращает интерфейс, через который система отправит пакет на этот адрес.
func (Linux) RouteIface(ip string) string {
	out, err := run("", "ip", "-j", "route", "get", ip)
	if err != nil {
		return ""
	}
	if r := parseRoutes(out); len(r) > 0 {
		return r[0].Dev
	}
	return ""
}

var errNoResolved = errors.New("нужна служба systemd-resolved, на этой системе её нет")

// validServer отбрасывает локальные адреса, чтобы посредник DNS не спрашивал сам себя.
func validServer(s string) bool {
	a, err := netip.ParseAddr(s)
	return err == nil && !a.IsLoopback()
}

// IsTunnel узнаёт интерфейс VPN.
func (Linux) IsTunnel(iface string) bool { return iface != "" && isTunnel(iface) }

// KillSwitchActive проверяет, что правила на месте: перезагрузка nftables стирает и чужие таблицы.
func (Linux) KillSwitchActive() bool {
	_, err := run("", "nft", "list", "chain", "inet", "laz", "output")
	return err == nil
}

// Package system меняет сетевые настройки macOS: маршруты в обход туннеля и kill switch.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Network — текущий выход в интернет без нашего туннеля.
type Network struct {
	Iface   string
	Gateway string
	Addr    string
	IPv6    bool
}

var ErrNoNetwork = errors.New("нет подключения к сети")

type MacOS struct{ GID int }

func run(stdin string, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var buf bytes.Buffer
	cmd.Stdout, cmd.Stderr = &buf, &buf
	err := cmd.Run()
	if err != nil {
		err = fmt.Errorf("%s: %w: %s", name, err, strings.TrimSpace(buf.String()))
	}
	return buf.String(), err
}

func (MacOS) Network() (Network, error) {
	out, err := run("", "/sbin/route", "-n", "get", "default")
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	n := parseDefaultRoute(out)
	if n.Iface == "" || n.Gateway == "" || strings.HasPrefix(n.Iface, "utun") {
		return Network{}, ErrNoNetwork
	}
	ifc, err := net.InterfaceByName(n.Iface)
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	addrs, _ := ifc.Addrs()
	for _, a := range addrs {
		p, err := netip.ParsePrefix(a.String())
		if err != nil {
			continue
		}
		ip := p.Addr().WithZone("")
		if ip.Is4() && n.Addr == "" {
			n.Addr = ip.String()
		}
		if ip.Is6() && ip.IsGlobalUnicast() && !ip.IsPrivate() {
			n.IPv6 = true
		}
	}
	if n.Addr == "" {
		return Network{}, ErrNoNetwork
	}
	return n, nil
}

func parseDefaultRoute(out string) (n Network) {
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), ":")
		switch v = strings.TrimSpace(v); k {
		case "interface":
			n.Iface = v
		case "gateway":
			n.Gateway = v
		}
	}
	if a, err := netip.ParseAddr(n.Gateway); err != nil || !a.Is4() {
		n.Gateway = ""
	}
	return n
}

// OtherVPN возвращает чужой туннель, который уже забрал весь трафик (Happ, Amnezia).
// VPN с маршрутами только до своих сетей, как рабочий OpenVPN, не считается помехой.
func (MacOS) OtherVPN(own string) string {
	out, err := run("", "/usr/sbin/netstat", "-rn", "-f", "inet")
	if err != nil {
		return ""
	}
	return parseOtherVPN(out, own)
}

func parseOtherVPN(out, own string) string {
	for line := range strings.Lines(out) {
		f := strings.Fields(line)
		if len(f) < 4 || !strings.HasPrefix(f[3], "utun") || f[3] == own {
			continue
		}
		switch f[0] {
		case "default", "0/1", "128.0/1":
			return f[3]
		}
	}
	return ""
}

// FreeTun выбирает свободное имя интерфейса.
func (MacOS) FreeTun() string {
	for i := 77; i < 256; i++ {
		name := fmt.Sprintf("utun%d", i)
		if _, err := net.InterfaceByName(name); err != nil {
			return name
		}
	}
	return "utun77"
}

func (MacOS) AddBypass(host, gateway string) error {
	_, _ = run("", "/sbin/route", "-n", "delete", "-host", host)
	_, err := run("", "/sbin/route", "-n", "add", "-host", host, gateway)
	return err
}

func (MacOS) DeleteBypass(host, gateway string) {
	_, _ = run("", "/sbin/route", "-n", "delete", "-host", host, gateway)
}

const anchor = "com.apple/laz" // системный pf.conf уже подключает com.apple/*, править его не нужно

var tokenRe = regexp.MustCompile(`Token : (\d+)`)

// KillSwitchOn загружает правила и включает pf. token — значение от прошлого включения.
func (m MacOS) KillSwitchOn(token string, bypass []string) (string, error) {
	main, err := run("", "/sbin/pfctl", "-sr")
	if err != nil {
		return token, err
	}
	if !strings.Contains(main, `anchor "com.apple/*"`) {
		if strings.Contains(main, "pass") || strings.Contains(main, "block") {
			return token, errors.New("файрвол pf настроен другой программой, kill switch включить нельзя")
		}
		if _, err := run("", "/sbin/pfctl", "-f", "/etc/pf.conf"); err != nil {
			return token, err
		}
	}
	if _, err := run(KillSwitchRules(m.GID, bypass), "/sbin/pfctl", "-a", anchor, "-f", "-"); err != nil {
		return token, err
	}
	if token != "" {
		if refs, err := run("", "/sbin/pfctl", "-s", "References"); err == nil && strings.Contains(refs, token) {
			return token, nil
		}
	}
	out, err := run("", "/sbin/pfctl", "-E")
	if err != nil {
		return "", err
	}
	t := tokenRe.FindStringSubmatch(out)
	if t == nil {
		return "", errors.New("pf не вернул токен включения")
	}
	return t[1], nil
}

func (MacOS) KillSwitchOff(token string) error {
	_, err := run("", "/sbin/pfctl", "-a", anchor, "-F", "rules")
	if token != "" {
		_, _ = run("", "/sbin/pfctl", "-X", token)
	}
	return err
}

// KillSwitchRules запрещает всё, что не разрешено явно: новый интерфейс (телефон, док)
// тоже окажется закрыт, а не станет дырой.
func KillSwitchRules(gid int, bypass []string) string {
	var b strings.Builder
	b.WriteString("pass out quick on lo0 all flags any keep state\n")
	utuns := make([]string, 0, 256)
	for i := range 256 {
		utuns = append(utuns, fmt.Sprintf("utun%d", i))
	}
	fmt.Fprintf(&b, "pass out quick on { %s } all flags any keep state\n", strings.Join(utuns, " "))
	fmt.Fprintf(&b, "pass out quick proto { tcp udp } from any to any group %d keep state\n", gid)
	b.WriteString("pass out quick inet proto udp from any port 68 to any port 67\n")
	b.WriteString("pass out quick inet from any to { 10.0.0.0/8 172.16.0.0/12 192.168.0.0/16 169.254.0.0/16 224.0.0.0/4 255.255.255.255 } flags any keep state\n")
	b.WriteString("pass out quick inet6 from any to { fe80::/10 ff00::/8 }\n")
	for _, h := range bypass {
		fmt.Fprintf(&b, "pass out quick inet from any to %s flags any keep state\n", h)
	}
	b.WriteString("block drop out quick all\n")
	return b.String()
}

func BootID() string {
	out, err := run("", "/usr/sbin/sysctl", "-n", "kern.bootsessionuuid")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

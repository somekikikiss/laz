// Package system меняет сетевые настройки операционной системы: маршруты в обход туннеля,
// kill switch и DNS. Для каждой системы своя реализация с одинаковыми методами.
package system

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os/exec"
	"strings"
	"time"
)

// Network — текущий выход в интернет без нашего туннеля.
type Network struct {
	Iface   string
	Gateway string
	Addr    string
	IPv6    bool
	ID      string // Android: сеть, по смене которой нужно переподключиться
}

var ErrNoNetwork = errors.New("нет подключения к сети")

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

// addAddrs дописывает к n адрес интерфейса и признак глобального IPv6.
func addAddrs(n *Network, addrs []net.Addr) {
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
}

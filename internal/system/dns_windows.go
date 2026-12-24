package system

import (
	"context"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// DNSListen — адрес, на котором работает защита DNS.
const DNSListen = "127.0.0.1:53"

// DNSOnTun — настройка DNS привязана к туннелю и исчезает вместе с ним.
const DNSOnTun = false

const nrptKey = `SYSTEM\CurrentControlSet\Services\Dnscache\Parameters\DnsPolicyConfig\{6C617A03-4C61-4A7A-9D51-2F6B0C7E13A4}`

// SetDNS ставит правило NRPT: Windows отправляет все запросы на ip и не спрашивает
// DNS остальных сетевых карт параллельно.
func (Windows) SetDNS(_, ip string) (stop func(), err error) {
	k, _, err := registry.CreateKey(registry.LOCAL_MACHINE, nrptKey, registry.SET_VALUE)
	if err != nil {
		return nil, err
	}
	defer k.Close()
	for _, err := range []error{
		k.SetStringsValue("Name", []string{"."}),
		k.SetStringValue("GenericDNSServers", ip),
		k.SetDWordValue("ConfigOptions", 8), // действует только GenericDNSServers
		k.SetDWordValue("Version", 2),
	} {
		if err != nil {
			ClearDNS()
			return nil, err
		}
	}
	reloadDNS()
	return ClearDNS, nil
}

// ClearDNS убирает правило. Реестр переживает падение службы, поэтому она вызывает это и при запуске.
func ClearDNS() {
	if registry.DeleteKey(registry.LOCAL_MACHINE, nrptKey) == nil {
		reloadDNS()
	}
}

// reloadDNS заставляет службу DNS перечитать правила и забыть старые ответы.
func reloadDNS() {
	if m, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT); err == nil {
		defer windows.CloseServiceHandle(m)
		if s, err := windows.OpenService(m, windows.StringToUTF16Ptr("Dnscache"), windows.SERVICE_PAUSE_CONTINUE); err == nil {
			var st windows.SERVICE_STATUS
			_ = windows.ControlService(s, windows.SERVICE_CONTROL_PARAMCHANGE, &st)
			_ = windows.CloseServiceHandle(s)
		}
	}
	_, _ = run("", tool("ipconfig.exe"), "/flushdns")
}

func tool(name string) string {
	dir, err := windows.GetSystemDirectory()
	if err != nil {
		dir = filepath.Join(os.Getenv("SystemRoot"), "System32")
	}
	return filepath.Join(dir, name)
}

// Lookup спрашивает имя так же, как это делают обычные программы.
func (Windows) Lookup(ctx context.Context, name string) {
	cmd := exec.CommandContext(ctx, tool("ping.exe"), "-4", "-n", "1", "-w", "1", name)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	_ = cmd.Run()
}

// DNS возвращает DNS-серверы и домены поиска физических сетевых карт.
func (Windows) DNS() (servers, search []string) {
	all, err := adapters()
	if err != nil {
		return nil, nil
	}
	seen := map[string]bool{}
	for luid, a := range all {
		if a.OperStatus != winipcfg.IfOperStatusUp || a.tunnel {
			continue
		}
		list, _ := luid.DNS()
		for _, ip := range list {
			if usableDNS(ip) && !seen[ip.String()] {
				seen[ip.String()] = true
				servers = append(servers, ip.String())
			}
		}
		if s := strings.ToLower(strings.Trim(a.DNSSuffix(), ".")); s != "" && !seen[s] {
			seen[s] = true
			search = append(search, s)
		}
	}
	return servers, search
}

func usableDNS(ip netip.Addr) bool {
	// fec0:0:0:ffff::1–3 Windows показывает, когда серверов IPv6 нет.
	return !ip.IsLoopback() && !netip.MustParsePrefix("fec0::/10").Contains(ip.WithZone(""))
}

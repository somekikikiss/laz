package system

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"path/filepath"

	"github.com/tailscale/wf"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
	"golang.zx2c4.com/wireguard/windows/tunnel/winipcfg"
)

// Windows меняет маршруты через IP Helper, kill switch — через Windows Filtering Platform.
type Windows struct{ bin string }

// New возвращает систему, на которой запущена служба. bin — папка с laz.exe и xray.exe.
func New(_ int, bin string) *Windows { return &Windows{bin: bin} }

// TunRoutes — маршруты, которые Xray направляет в туннель.
func TunRoutes(ipv6 bool) []string {
	r := []string{"0.0.0.0/1", "128.0.0.0/1"}
	if ipv6 {
		r = append(r, "::/1", "8000::/1")
	}
	return r
}

const (
	ifTypePPP     = 23
	ifTypeVirtual = 53 // Wintun: Laz, WireGuard и другие VPN
	ifTypeTunnel  = 131
)

type adapter struct {
	*winipcfg.IPAdapterAddresses
	tunnel bool
}

func adapters() (map[winipcfg.LUID]adapter, error) {
	list, err := winipcfg.GetAdaptersAddresses(windows.AF_UNSPEC, winipcfg.GAAFlagIncludeGateways)
	if err != nil {
		return nil, err
	}
	m := map[winipcfg.LUID]adapter{}
	for _, a := range list {
		t := a.IfType
		m[a.LUID] = adapter{a, t == ifTypePPP || t == ifTypeVirtual || t == ifTypeTunnel}
	}
	return m, nil
}

func (Windows) Network() (Network, error) {
	all, err := adapters()
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	var best *winipcfg.MibIPforwardRow2
	var bestMetric uint32
	for i := range routes {
		r := &routes[i]
		a, ok := all[r.InterfaceLUID]
		if !ok || a.tunnel || a.OperStatus != winipcfg.IfOperStatusUp || r.DestinationPrefix.PrefixLength != 0 {
			continue
		}
		if m := r.Metric + a.Ipv4Metric; best == nil || m < bestMetric {
			best, bestMetric = r, m
		}
	}
	if best == nil {
		return Network{}, ErrNoNetwork
	}
	n := Network{Iface: all[best.InterfaceLUID].FriendlyName()}
	if gw := best.NextHop.Addr(); !gw.IsUnspecified() {
		n.Gateway = gw.String()
	}
	ifc, err := net.InterfaceByIndex(int(best.InterfaceIndex))
	if err != nil {
		return Network{}, ErrNoNetwork
	}
	addrs, _ := ifc.Addrs()
	addAddrs(&n, addrs)
	if n.Addr == "" {
		return Network{}, ErrNoNetwork
	}
	return n, nil
}

// OtherVPN возвращает чужой туннель, который уже забрал весь трафик.
func (Windows) OtherVPN(own string) string {
	all, err := adapters()
	if err != nil {
		return ""
	}
	routes, err := winipcfg.GetIPForwardTable2(windows.AF_INET)
	if err != nil {
		return ""
	}
	for i := range routes {
		a, ok := all[routes[i].InterfaceLUID]
		if ok && a.tunnel && a.OperStatus == winipcfg.IfOperStatusUp && routes[i].DestinationPrefix.PrefixLength <= 1 && a.FriendlyName() != own {
			return a.FriendlyName()
		}
	}
	return ""
}

func (Windows) FreeTun() string {
	for i := range 100 {
		name := fmt.Sprintf("Laz%d", i)
		if _, err := net.InterfaceByName(name); err != nil {
			return name
		}
	}
	return "Laz0"
}

func luidByName(name string) (winipcfg.LUID, error) {
	ifc, err := net.InterfaceByName(name)
	if err != nil {
		return 0, err
	}
	return winipcfg.LUIDFromIndex(uint32(ifc.Index))
}

func bypassRoute(host string, n Network) (luid winipcfg.LUID, dst netip.Prefix, hop netip.Addr, err error) {
	if luid, err = luidByName(n.Iface); err != nil {
		return
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return
	}
	hop = netip.IPv4Unspecified()
	if n.Gateway != "" {
		hop, err = netip.ParseAddr(n.Gateway)
	}
	return luid, netip.PrefixFrom(ip, 32), hop, err
}

func (Windows) AddBypass(host string, n Network) error {
	luid, dst, hop, err := bypassRoute(host, n)
	if err != nil {
		return err
	}
	if err = luid.AddRoute(dst, hop, 0); errors.Is(err, windows.ERROR_OBJECT_ALREADY_EXISTS) {
		return nil
	}
	return err
}

func (Windows) DeleteBypass(host string, n Network) {
	if luid, dst, hop, err := bypassRoute(host, n); err == nil {
		_ = luid.DeleteRoute(dst, hop)
	}
}

var (
	ksProvider = wf.ProviderID(guid(0x6c617a01))
	ksSublayer = wf.SublayerID(guid(0x6c617a02))
)

func guid(n uint32) windows.GUID {
	return windows.GUID{Data1: n, Data2: 0x4c61, Data3: 0x4a7a, Data4: [8]byte{0x9d, 0x51, 0x2f, 0x6b, 0x0c, 0x7e, 0x13, 0xa4}}
}

// session открывает фильтр Windows. Правила остаются и после падения службы, до перезагрузки.
func session() (*wf.Session, error) {
	return wf.New(&wf.Options{Name: "Laz", Description: "Laz kill switch"})
}

// KillSwitchOn сначала добавляет новые правила и только потом убирает прежние: окна без защиты нет.
func (w Windows) KillSwitchOn(_ string, bypass, dns []string) (string, error) {
	s, err := session()
	if err != nil {
		return "", err
	}
	defer s.Close()
	old, err := ownRules(s)
	if err != nil {
		return "", err
	}
	exists := func(err error) bool { return err == nil || errors.Is(err, windows.Errno(0x80320009)) } // FWP_E_ALREADY_EXISTS
	if err := s.AddProvider(&wf.Provider{ID: ksProvider, Name: "Laz"}); !exists(err) {
		return "", err
	}
	if err := s.AddSublayer(&wf.Sublayer{ID: ksSublayer, Name: "Laz kill switch", Provider: ksProvider, Weight: 0xffff}); !exists(err) {
		return "", err
	}
	rules, err := w.rules(bypass, dns)
	if err != nil {
		return "", err
	}
	for i, r := range rules {
		if err := s.AddRule(r); err != nil {
			for _, added := range rules[:i] {
				_ = s.DeleteRule(added.ID)
			}
			return "", fmt.Errorf("правило %q: %w", r.Name, err)
		}
	}
	for _, id := range old {
		if err := s.DeleteRule(id); err != nil {
			return "", err
		}
	}
	return "wfp", nil
}

func (Windows) KillSwitchOff(string) error {
	s, err := session()
	if err != nil {
		return err
	}
	defer s.Close()
	old, err := ownRules(s)
	if err != nil {
		return err
	}
	var errs []error
	for _, id := range old {
		errs = append(errs, s.DeleteRule(id))
	}
	_ = s.DeleteSublayer(ksSublayer)
	_ = s.DeleteProvider(ksProvider)
	return errors.Join(errs...)
}

func ownRules(s *wf.Session) (ids []wf.RuleID, err error) {
	rules, err := s.Rules()
	if err != nil {
		return nil, err
	}
	for _, r := range rules {
		if r.Provider == ksProvider {
			ids = append(ids, r.ID)
		}
	}
	return ids, nil
}

func (w Windows) rules(bypass, dns []string) ([]*wf.Rule, error) {
	var out []*wf.Rule
	var gerr error
	add := func(name string, layer wf.LayerID, weight uint64, action wf.Action, m ...*wf.Match) {
		id, err := windows.GenerateGUID()
		if err != nil {
			gerr = err
		}
		out = append(out, &wf.Rule{
			ID: wf.RuleID(id), Name: "Laz: " + name, Layer: layer, Sublayer: ksSublayer, Provider: ksProvider,
			Weight: weight, Conditions: m, Action: action, HardAction: action == wf.ActionBlock,
		})
	}
	const allow, deny = 10, 1
	nets := map[wf.LayerID][]string{
		wf.LayerALEAuthConnectV4: {"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "224.0.0.0/4", "255.255.255.255/32"},
		wf.LayerALEAuthConnectV6: {"fe80::/10", "ff00::/8"},
	}
	for _, h := range bypass {
		nets[wf.LayerALEAuthConnectV4] = append(nets[wf.LayerALEAuthConnectV4], h+"/32")
	}
	for layer, prefixes := range nets {
		for _, exe := range []string{"laz.exe", "xray.exe"} {
			id, err := wf.AppID(filepath.Join(w.bin, exe))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", exe, err)
			}
			add(exe, layer, allow, wf.ActionPermit, &wf.Match{Field: wf.FieldALEAppID, Op: wf.MatchTypeEqual, Value: id})
		}
		add("loopback", layer, allow, wf.ActionPermit, &wf.Match{Field: wf.FieldFlags, Op: wf.MatchTypeFlagsAllSet, Value: wf.ConditionFlagIsLoopback})
		for _, t := range []uint32{ifTypeVirtual, ifTypePPP} {
			add("tunnel", layer, allow, wf.ActionPermit, &wf.Match{Field: wf.FieldInterfaceType, Op: wf.MatchTypeEqual, Value: t})
		}
		for _, p := range prefixes {
			add(p, layer, allow, wf.ActionPermit, &wf.Match{Field: wf.FieldIPRemoteAddress, Op: wf.MatchTypeEqual, Value: netip.MustParsePrefix(p)})
		}
		add("block", layer, deny, wf.ActionBlock)
	}
	for _, ip := range dns {
		a, err := netip.ParseAddr(ip)
		if err != nil {
			return nil, err
		}
		layer := wf.LayerALEAuthConnectV4
		if a.Is6() {
			layer = wf.LayerALEAuthConnectV6
		}
		add("dns "+ip, layer, allow, wf.ActionPermit,
			&wf.Match{Field: wf.FieldIPRemoteAddress, Op: wf.MatchTypeEqual, Value: a},
			&wf.Match{Field: wf.FieldIPRemotePort, Op: wf.MatchTypeEqual, Value: uint16(53)})
	}
	return out, gerr
}

// BootID — счётчик загрузок Windows.
func BootID() string {
	k, err := registry.OpenKey(registry.LOCAL_MACHINE, `SYSTEM\CurrentControlSet\Control\Session Manager\Memory Management\PrefetchParameters`, registry.QUERY_VALUE)
	if err != nil {
		return ""
	}
	defer k.Close()
	v, _, err := k.GetIntegerValue("BootId")
	if err != nil {
		return ""
	}
	return fmt.Sprint(v)
}

// RouteIface возвращает интерфейс, через который система отправит пакет на этот адрес.
func (Windows) RouteIface(ip string) string {
	a, err := netip.ParseAddr(ip)
	if err != nil {
		return ""
	}
	var sa windows.Sockaddr = &windows.SockaddrInet6{Addr: a.As16()}
	if a.Is4() {
		sa = &windows.SockaddrInet4{Addr: a.As4()}
	}
	var index uint32
	if windows.GetBestInterfaceEx(sa, &index) != nil {
		return ""
	}
	ifc, err := net.InterfaceByIndex(int(index))
	if err != nil {
		return ""
	}
	return ifc.Name
}

// IsTunnel узнаёт интерфейс VPN.
func (Windows) IsTunnel(iface string) bool {
	luid, err := luidByName(iface)
	if err != nil {
		return false
	}
	all, err := adapters()
	return err == nil && all[luid].tunnel
}

// KillSwitchActive проверяет, что правила на месте.
func (Windows) KillSwitchActive() bool {
	s, err := session()
	if err != nil {
		return false
	}
	defer s.Close()
	ids, err := ownRules(s)
	return err == nil && len(ids) > 0
}

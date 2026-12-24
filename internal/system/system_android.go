package system

import (
	"context"
	"sync"
)

// Android: маршруты, DNS и защиту от утечек настраивает VpnService, а приложение исключено
// из своего же туннеля. Здесь остаётся только знать, какая сеть сейчас работает.
type Android struct {
	mu  sync.Mutex
	net Network
}

// SetNetwork сообщает о смене сети. Пустая строка — сети нет.
func (a *Android) SetNetwork(id string) {
	a.mu.Lock()
	a.net = Network{ID: id}
	a.mu.Unlock()
}

func (a *Android) Network() (Network, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.net.ID == "" {
		return Network{}, ErrNoNetwork
	}
	return a.net, nil
}

func (*Android) OtherVPN(string) string                                  { return "" }
func (*Android) FreeTun() string                                         { return "laz" }
func (*Android) AddBypass(string, Network) error                         { return nil }
func (*Android) DeleteBypass(string, Network)                            {}
func (*Android) KillSwitchOn(string, []string, []string) (string, error) { return "", nil }
func (*Android) KillSwitchActive() bool                                  { return true }
func (*Android) KillSwitchOff(string) error                              { return nil }
func (*Android) SetDNS(string, string) (func(), error)                   { return func() {}, nil }
func (*Android) Lookup(context.Context, string)                          {}
func (*Android) DNS() (servers, search []string)                         { return nil, nil }
func (*Android) RouteIface(string) string                                { return "" }
func (*Android) IsTunnel(string) bool                                    { return false }

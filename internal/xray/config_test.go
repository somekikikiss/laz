package xray

import (
	"testing"

	"laz/internal/link"
)

// Vision без -udp443 отбрасывает HTTP/3 и DNS по HTTP/3 молча, и программы ждут впустую.
func TestVisionPassesUDP443(t *testing.T) {
	for _, flow := range []string{"xtls-rprx-vision", "xtls-rprx-vision-udp443", ""} {
		s := outbound("proxy", Target{Link: &link.VLESS{Flow: flow}}, "")["settings"].(obj)
		want := any("xtls-rprx-vision-udp443")
		if flow == "" {
			want = nil
		}
		if s["flow"] != want {
			t.Errorf("flow %q: в конфиге %v", flow, s["flow"])
		}
	}
}

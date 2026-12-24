//go:build !android

package system

import (
	"os/exec"
	"strings"
	"testing"
)

func TestParseResolvConf(t *testing.T) {
	servers, search := parseResolvConf("# x\nnameserver 127.0.0.53\nnameserver 10.255.77.1\nnameserver 192.0.2.1\nsearch corp. example.com .\n")
	if strings.Join(servers, " ") != "192.0.2.1" || strings.Join(search, " ") != "corp example.com" {
		t.Fatal(servers, search)
	}
}

func TestBypassRoute(t *testing.T) {
	got := strings.Join(bypassRoute("replace", "192.0.2.1", Network{Iface: "eth0", Gateway: "10.0.0.1"}), " ")
	if got != "route replace 192.0.2.1/32 via 10.0.0.1 dev eth0" {
		t.Fatal(got)
	}
}

func TestKillSwitchRulesAccepted(t *testing.T) {
	if _, err := exec.LookPath("nft"); err != nil {
		t.Skip("нет nft")
	}
	if out, err := run(KillSwitchRules(4499, []string{"192.0.2.1"}, []string{"192.0.2.53", "2001:db8::53"}), "nft", "-c", "-f", "-"); err != nil {
		if strings.Contains(out, "not permitted") {
			t.Skip("нужны права root")
		}
		t.Fatal(err)
	}
}

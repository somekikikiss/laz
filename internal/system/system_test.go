package system

import (
	"os/exec"
	"strconv"
	"strings"
	"testing"
)

func TestParseDefaultRoute(t *testing.T) {
	n := parseDefaultRoute("   route to: default\n    gateway: 192.168.1.1\n  interface: en0\n")
	if n.Iface != "en0" || n.Gateway != "192.168.1.1" {
		t.Fatal(n)
	}
	if n := parseDefaultRoute("    gateway: link#5\n  interface: en0\n"); n.Gateway != "" {
		t.Fatal(n)
	}
}

func TestParseOtherVPN(t *testing.T) {
	happ := "default 192.168.1.1 UGScg en0\n1 172.18.0.1 UGSc utun9\n128.0/1 172.18.0.1 UGSc utun9\n"
	work := "default 192.168.1.1 UGScg en0\n10.20/16 10.20.0.1 UGSc utun4\n5.1.2.3/32 10.20.0.1 UGSc utun4\n"
	if got := parseOtherVPN(happ+work, "utun77"); got != "utun9" {
		t.Fatal(got)
	}
	if got := parseOtherVPN(happ, "utun9"); got != "" {
		t.Fatal("свой туннель принят за чужой", got)
	}
	if got := parseOtherVPN(work, ""); got != "" {
		t.Fatal("рабочий VPN принят за помеху", got)
	}
}

// pfctl -n только проверяет синтаксис и ничего не меняет.
func TestKillSwitchRulesSyntax(t *testing.T) {
	rules := KillSwitchRules(4499, []string{"192.0.2.7"})
	if !strings.HasSuffix(rules, "block drop out quick all\n") {
		t.Fatal("последним должен быть полный запрет")
	}
	cmd := exec.Command("/sbin/pfctl", "-n", "-f", "-")
	cmd.Stdin = strings.NewReader(rules)
	out, err := cmd.CombinedOutput()
	if strings.Contains(string(out), "Permission denied") {
		t.Skip("проверка синтаксиса pf требует root")
	}
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestParseDNS(t *testing.T) {
	servers, search := parseDNS("<dictionary> {\n  SearchDomains : <array> {\n    0 : openvpn\n  }\n  ServerAddresses : <array> {\n    0 : 10.0.0.1\n    1 : 127.0.0.1\n    2 : fe80::1%en0\n  }\n  __ORDER__ : 0\n}\n")
	if len(search) != 1 || search[0] != "openvpn" || len(servers) != 2 || servers[1] != "fe80::1%en0" {
		t.Fatal(servers, search)
	}
}

// Счётчики читаются из структуры ядра по смещениям, поэтому сверяем их с netstat.
func TestTraffic(t *testing.T) {
	down, up, err := MacOS{}.Traffic("lo0")
	if err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command("/usr/sbin/netstat", "-bI", "lo0").Output()
	if err != nil {
		t.Fatal(err)
	}
	f := strings.Fields(strings.Split(string(out), "\n")[1])
	in, _ := strconv.ParseUint(f[5], 10, 64)
	sent, _ := strconv.ParseUint(f[8], 10, 64)
	near := func(a uint32, b uint64) bool { return uint32(b)-a < 64<<20 } // netstat запущен чуть позже
	if !near(down, in) || !near(up, sent) {
		t.Fatalf("у нас %d/%d, в netstat %d/%d", down, up, in, sent)
	}
}

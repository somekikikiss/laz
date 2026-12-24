package system

import (
	"os/exec"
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
	work := "default 192.168.1.1 UGScg en0\n10.143/16 10.143.64.1 UGSc utun4\n5.1.2.3/32 10.143.64.1 UGSc utun4\n"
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

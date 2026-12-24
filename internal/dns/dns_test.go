package dns

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

// answerA строит ответ с одним адресом, имя — ссылкой на вопрос.
func answerA(q []byte, ip string) []byte {
	_, end, _ := question(q)
	r := reply(q, end, 0)
	r[7] = 1
	a := netip.MustParseAddr(ip).As4()
	return append(append(r, 0xc0, 12, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4), a[:]...)
}

func TestProxy(t *testing.T) {
	remote := errors.New("туннеля нет")
	p := &Proxy{
		Local:  func(n string) bool { return n == "work.example" },
		System: func() []string { return nil },
		Seen:   func(n string) bool { return n == "probe.example" },
		Remote: func(_ context.Context, q []byte) ([]byte, error) {
			name, end, _ := question(q)
			switch name {
			case "site.example":
				return answerA(q, "192.0.2.7"), nil
			case "big.example":
				return append(answerA(q, "192.0.2.8"), make([]byte, 2000)...), nil
			case "none.example":
				return reply(q, end, nxdomain), nil
			}
			return nil, remote
		},
	}
	if err := p.Start("127.0.0.1:0"); err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	ask := func(network, name string) []byte {
		t.Helper()
		r, err := Exchange(t.Context(), network, p.Addr(), QueryA(name))
		if err != nil {
			t.Fatal(name, err)
		}
		return r
	}
	for _, network := range []string{"udp", "tcp"} {
		if a := ParseA(ask(network, "site.example")); len(a) != 1 || a[0].String() != "192.0.2.7" {
			t.Error(network, a)
		}
	}
	if r := ask("udp", "big.example"); r[2]&2 == 0 || len(r) > 512 {
		t.Error("длинный ответ не обрезан")
	}
	if a := ParseA(ask("tcp", "big.example")); len(a) != 1 {
		t.Error("по TCP нужен полный ответ")
	}
	for name, code := range map[string]byte{"none.example": nxdomain, "probe.example": nxdomain, "fail.example": servfail, "work.example": servfail} {
		if r := ask("udp", name); r[3]&15 != code {
			t.Errorf("%s: код %d, нужен %d", name, r[3]&15, code)
		}
	}
}

func FuzzParse(f *testing.F) {
	f.Add(QueryA("a.example"))
	f.Add(answerA(QueryA("a.example"), "192.0.2.1"))
	f.Fuzz(func(_ *testing.T, b []byte) {
		if _, end, ok := question(b); ok {
			_ = truncate(b, append(reply(b, end, 0), make([]byte, 2000)...))
		}
		_ = ParseA(b)
	})
}

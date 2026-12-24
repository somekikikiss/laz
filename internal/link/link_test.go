package link

import (
	"encoding/base64"
	"strings"
	"testing"
)

const (
	id     = "11111111-2222-3333-4444-555555555555"
	vision = "vless://" + id + "@192.0.2.1:443?type=tcp&security=reality&encryption=none&flow=xtls-rprx-vision&sni=example.com&fp=firefox&pbk=KEY&sid=ab12#%D0%94%D0%BE%D0%BC"
	xhttp  = "vless://" + id + "@[2001:db8::1]:8443?type=xhttp&security=reality&sni=example.com&pbk=KEY&path=%2Fapi&mode=auto&extra=%7B%22xmux%22%3A%7B%22maxConnections%22%3A%222-3%22%7D%7D#X"
)

func TestParse(t *testing.T) {
	v, err := Parse(vision)
	if err != nil {
		t.Fatal(err)
	}
	if v.Name != "Дом" || v.Network != "raw" || v.Flow != "xtls-rprx-vision" || v.Port != 443 || v.Fingerprint != "firefox" || v.ShortID != "ab12" {
		t.Fatalf("%+v", v)
	}
	v, err = Parse(xhttp)
	if err != nil {
		t.Fatal(err)
	}
	if v.Host != "2001:db8::1" || v.Path != "/api" || v.Mode != "auto" || len(v.Extra) == 0 {
		t.Fatalf("%+v", v)
	}
}

func TestParseRejectsWithoutLeakingSecrets(t *testing.T) {
	for name, raw := range map[string]string{
		"протокол":      "vmess://abcdef",
		"порт":          strings.Replace(vision, ":443", ":99999", 1),
		"uuid":          strings.Replace(vision, id, "secret-id", 1),
		"без pbk":       strings.Replace(vision, "pbk=KEY&", "", 1),
		"extra":         strings.Replace(xhttp, "extra=%7B", "extra=", 1),
		"insecure":      "vless://" + id + "@h.example:443?security=tls&allowInsecure=1",
		"без шифра":     "vless://" + id + "@h.example:443",
		"транспорт kcp": strings.Replace(vision, "type=tcp", "type=kcp", 1),
	} {
		_, err := Parse(raw)
		if err == nil {
			t.Errorf("%s: ожидалась ошибка", name)
			continue
		}
		if strings.Contains(err.Error(), id) || strings.Contains(err.Error(), "secret-id") {
			t.Errorf("%s: ключ попал в ошибку: %v", name, err)
		}
	}
}

func TestParseList(t *testing.T) {
	body := vision + "\r\n" + xhttp + "\nvmess://zzz\n" + vision + "\n"
	for name, b := range map[string]string{
		"текст":      body,
		"base64":     base64.StdEncoding.EncodeToString([]byte(body)),
		"base64 url": base64.RawURLEncoding.EncodeToString([]byte(body)),
	} {
		links, skipped, err := ParseList(b)
		if err != nil || len(links) != 2 || skipped != 1 {
			t.Errorf("%s: links=%d skipped=%d err=%v", name, len(links), skipped, err)
		}
	}
	for _, bad := range []string{"", "hello", `[{"outbounds":[]}]`, "<html>"} {
		if _, _, err := ParseList(bad); err == nil {
			t.Errorf("%q: ожидалась ошибка", bad)
		}
	}
}

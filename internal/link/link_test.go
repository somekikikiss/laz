package link

import (
	"encoding/base64"
	"fmt"
	"net/url"
	"strings"
	"testing"
)

const (
	id     = "11111111-2222-3333-4444-555555555555"
	key    = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	vision = "vless://" + id + "@192.0.2.1:443?type=tcp&security=reality&encryption=none&flow=xtls-rprx-vision&sni=example.com&fp=firefox&pbk=" + key + "&sid=ab12#%D0%94%D0%BE%D0%BC"
	xhttp  = "vless://" + id + "@[2001:db8::1]:8443?type=xhttp&security=reality&sni=example.com&pbk=" + key + "&path=%2Fapi&mode=auto&extra=%7B%22xmux%22%3A%7B%22maxConnections%22%3A%222-3%22%7D%7D#X"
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
		"протокол":       "vmess://abcdef",
		"порт":           strings.Replace(vision, ":443", ":99999", 1),
		"uuid":           strings.Replace(vision, id, "secret-id", 1),
		"без pbk":        strings.Replace(vision, "pbk="+key+"&", "", 1),
		"extra":          strings.Replace(xhttp, "extra=%7B", "extra=", 1),
		"insecure":       "vless://" + id + "@h.example:443?security=tls&allowInsecure=1",
		"без шифра":      "vless://" + id + "@h.example:443",
		"ключ pbk":       strings.Replace(vision, key, "K", 1),
		"sid":            strings.Replace(vision, "sid=ab12", "sid=zz", 1),
		"flow":           strings.Replace(vision, "xtls-rprx-vision", "zzz", 1),
		"вход без шифра": withExtra(`{"downloadSettings":{"address":"h.example","port":443,"network":"xhttp","security":"none"}}`),
		"транспорт kcp":  strings.Replace(vision, "type=tcp", "type=kcp", 1),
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

func withExtra(extra string) string {
	return "vless://" + id + "@h.example:443?type=xhttp&security=tls&sni=example.com&extra=" + url.QueryEscape(extra)
}

// Xray работает от root, поэтому ссылка не должна заставить его открыть или записать файл.
func TestExtraKeepsOnlyKnownFields(t *testing.T) {
	v, err := Parse(withExtra(`{"xPaddingBytes":"100-200","noGRPCHeader":true,"scMaxEachPostBytes":1000,"unknown":{"a":1},"XMUX":{"evil":1},
		"xmux":{"maxConcurrency":"1-2","evil":"/x"},
		"downloadSettings":{"address":"h.example","port":443,"network":"xhttp","security":"tls","sockopt":{"interface":"x"},
			"tlsSettings":{"serverName":"a.example","fingerprint":"unsafe","masterKeyLog":"/victim","MasterKeyLog":"/victim","certificates":[{"certificateFile":"/dev/zero"}]},
			"xhttpSettings":{"path":"/p","extra":{"downloadSettings":{}},"downloadSettings":{}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"downloadSettings":{"address":"h.example","network":"xhttp","port":443,"security":"tls",` +
		`"tlsSettings":{"fingerprint":"chrome","serverName":"a.example"},"xhttpSettings":{"path":"/p"}},` +
		`"noGRPCHeader":true,"scMaxEachPostBytes":1000,"xPaddingBytes":"100-200","xmux":{"maxConcurrency":"1-2"}}`
	if string(v.Extra) != want {
		t.Errorf("получили %s\nнужно    %s", v.Extra, want)
	}
}

func TestLimits(t *testing.T) {
	v, err := Parse("vless://" + id + "@h.example:443?security=tls#%1b%5D0;x%07%0aVPN%E2%80%AE")
	if err != nil || v.Name != "]0;xVPN" {
		t.Errorf("имя %q, %v", v.Name, err)
	}
	var b strings.Builder
	for i := range maxServers + 5 {
		fmt.Fprintf(&b, "vless://%s@h.example:443?security=tls#%d\n", id, i)
	}
	if links, skipped, err := ParseList(b.String()); err != nil || len(links) != maxServers || skipped != 5 {
		t.Error(len(links), skipped, err)
	}
}

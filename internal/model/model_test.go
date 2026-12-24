package model

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestNormalizeRule(t *testing.T) {
	for in, want := range map[string]string{
		"https://Example.ru/path?x=1": "domain:example.ru",
		"*.example.org":               "domain:example.org",
		"example.com:8443":            "domain:example.com",
		"full:a.example.com":          "full:a.example.com",
		"geosite:Steam":               "geosite:steam",
		"geoip:ru":                    "geoip:ru",
		"10.1.2.3/8":                  "10.0.0.0/8",
		"1.1.1.1":                     "1.1.1.1",
		"2001:db8::1":                 "2001:db8::1",
		"keyword:google":              "keyword:google",
	} {
		r, err := NormalizeRule(Rule{Action: Direct, Value: in})
		if err != nil || r.Value != want {
			t.Errorf("%q → %q, %v; нужно %q", in, r.Value, err, want)
		}
	}
	for _, bad := range []string{"", "a b", "geosite:../x", "regexp:(", "ext:file:tag", "сайт.рф"} {
		if r, err := NormalizeRule(Rule{Action: Direct, Value: bad}); err == nil {
			t.Errorf("%q принято как %q", bad, r.Value)
		}
	}
	if _, err := NormalizeRule(Rule{Action: "x", Value: "a.ru"}); err == nil {
		t.Error("неизвестное действие принято")
	}
}

func TestSaveLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	s, err := Load(p)
	if err != nil || !s.Settings.KillSwitch {
		t.Fatal(s, err)
	}
	s.SelectedID = "x"
	s.Settings.KillSwitch = false
	if err := Save(p, s); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(p)
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 { // в Windows права задаёт папка
		t.Fatal(fi.Mode())
	}
	got, err := Load(p)
	if err != nil || got.SelectedID != "x" || got.Settings.KillSwitch {
		t.Fatal(got, err)
	}
	_ = os.WriteFile(p, []byte("{"), 0o600)
	if _, err := Load(p); err == nil {
		t.Fatal("повреждённый файл принят")
	}
}

func TestNormalizeSettings(t *testing.T) {
	s, err := NormalizeSettings(Settings{BypassHosts: []string{" 192.0.2.7 ", ""}})
	if err != nil || len(s.BypassHosts) != 1 || s.BypassHosts[0] != "192.0.2.7" {
		t.Fatal(s, err)
	}
	for _, bad := range []string{"0.0.0.0", "x", "::1", "10.0.0.0/8", "1.1.1.1; rm"} {
		if _, err := NormalizeSettings(Settings{BypassHosts: []string{bad}}); err == nil {
			t.Errorf("%q принято", bad)
		}
	}
}

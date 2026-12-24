package link

import (
	"encoding/json"
	"errors"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Ссылка приходит из чужих рук, а Xray работает от root и по настройкам умеет читать и писать файлы
// (masterKeyLog, certificateFile). Поэтому extra собираем заново и берём только известные безопасные поля.

type fieldKind int

const (
	kindText fieldKind = iota
	kindBool
	kindRange // число или «100-200»
	kindHeaders
	kindXmux
	kindDownload
)

var xhttpFields = map[string]fieldKind{
	"host": kindText, "path": kindText, "mode": kindText, "headers": kindHeaders,
	"xPaddingBytes": kindRange, "xPaddingObfsMode": kindBool, "xPaddingKey": kindText, "xPaddingHeader": kindText,
	"xPaddingPlacement": kindText, "xPaddingMethod": kindText, "uplinkHTTPMethod": kindText,
	"sessionIDPlacement": kindText, "sessionIDKey": kindText, "sessionIDTable": kindText, "sessionIDLength": kindRange,
	"seqPlacement": kindText, "seqKey": kindText, "uplinkDataPlacement": kindText, "uplinkDataKey": kindText,
	"uplinkChunkSize": kindRange, "noGRPCHeader": kindBool, "noSSEHeader": kindBool,
	"scMaxEachPostBytes": kindRange, "scMinPostsIntervalMs": kindRange, "scMaxBufferedPosts": kindRange,
	"scStreamUpServerSecs": kindRange, "xmux": kindXmux, "downloadSettings": kindDownload,
}

var xmuxFields = map[string]fieldKind{
	"maxConcurrency": kindRange, "maxConnections": kindRange, "cMaxReuseTimes": kindRange,
	"hMaxRequestTimes": kindRange, "hMaxReusableSecs": kindRange, "hKeepAlivePeriod": kindRange,
}

var (
	errExtra = errors.New("поле extra в ссылке повреждено")
	rangeRe  = regexp.MustCompile(`^-?\d{1,10}(-\d{1,10})?$`)
	hostRe   = regexp.MustCompile(`^[A-Za-z0-9_]([A-Za-z0-9_-]*\.)*[A-Za-z0-9_-]+$`)
)

func cleanExtra(raw string) (json.RawMessage, error) {
	var in map[string]json.RawMessage
	if json.Unmarshal([]byte(raw), &in) != nil {
		return nil, errExtra
	}
	out, err := pick(in, xhttpFields)
	if err != nil || len(out) == 0 {
		return nil, err
	}
	return json.Marshal(out)
}

// pick берёт поля из списка fields, остальные отбрасывает.
func pick(in map[string]json.RawMessage, fields map[string]fieldKind) (map[string]any, error) {
	out := map[string]any{}
	for name, kind := range fields {
		raw, ok := in[name]
		if !ok || string(raw) == "null" {
			continue
		}
		v, err := value(raw, kind)
		if err != nil {
			return nil, err
		}
		out[name] = v
	}
	return out, nil
}

func value(raw json.RawMessage, kind fieldKind) (any, error) {
	switch kind {
	case kindText:
		var s string
		if json.Unmarshal(raw, &s) != nil || len(s) > 4096 {
			return nil, errExtra
		}
		return s, nil
	case kindBool:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, errExtra
		}
		return b, nil
	case kindRange:
		if s := strings.Trim(string(raw), `"`); !rangeRe.MatchString(s) {
			return nil, errExtra
		}
		return raw, nil
	case kindHeaders:
		var h map[string]string
		if json.Unmarshal(raw, &h) != nil || len(h) > 50 {
			return nil, errExtra
		}
		return h, nil
	}
	var in map[string]json.RawMessage
	if json.Unmarshal(raw, &in) != nil {
		return nil, errExtra
	}
	if kind == kindXmux {
		return pick(in, xmuxFields)
	}
	return cleanDownload(raw)
}

// cleanDownload — отдельный сервер для входящего потока. Шифрование обязательно, как и у основного.
func cleanDownload(raw json.RawMessage) (any, error) {
	var in struct {
		Address         string `json:"address"`
		Port            int    `json:"port"`
		Network         string `json:"network"`
		Security        string `json:"security"`
		RealitySettings struct {
			ServerName, Fingerprint, PublicKey, Password, ShortID, SpiderX string
		} `json:"realitySettings"`
		TLSSettings struct {
			ServerName, Fingerprint string
			ALPN                    []string
		} `json:"tlsSettings"`
		XHTTPSettings     map[string]json.RawMessage `json:"xhttpSettings"`
		SplitHTTPSettings map[string]json.RawMessage `json:"splithttpSettings"`
	}
	if json.Unmarshal(raw, &in) != nil {
		return nil, errExtra
	}
	if _, err := netip.ParseAddr(in.Address); err != nil && !hostRe.MatchString(in.Address) || in.Port < 1 || in.Port > 65535 {
		return nil, errExtra
	}
	if in.Network != "xhttp" && in.Network != "splithttp" {
		return nil, errExtra
	}
	out := map[string]any{"address": in.Address, "port": in.Port, "network": "xhttp", "security": in.Security}
	switch in.Security {
	case "reality":
		r := in.RealitySettings
		key := or(r.PublicKey, r.Password)
		if err := checkReality(key, r.ShortID, r.ServerName); err != nil {
			return nil, err
		}
		out["realitySettings"] = map[string]any{"serverName": r.ServerName, "fingerprint": fingerprint(r.Fingerprint),
			"publicKey": key, "shortId": r.ShortID, "spiderX": spider(r.SpiderX)}
	case "tls":
		t := map[string]any{"serverName": in.TLSSettings.ServerName, "fingerprint": fingerprint(in.TLSSettings.Fingerprint)}
		if len(in.TLSSettings.ALPN) > 0 {
			t["alpn"] = in.TLSSettings.ALPN
		}
		out["tlsSettings"] = t
	default:
		return nil, errors.New("в ссылке нет шифрования входящего потока (downloadSettings)")
	}
	x := in.XHTTPSettings
	if x == nil {
		x = in.SplitHTTPSettings
	}
	// Вложенные extra и downloadSettings здесь не нужны.
	fields := map[string]fieldKind{}
	for k, v := range xhttpFields {
		if v != kindDownload {
			fields[k] = v
		}
	}
	settings, err := pick(x, fields)
	if err != nil {
		return nil, err
	}
	out["xhttpSettings"] = settings
	return out, nil
}

// --- Поля, из-за которых Xray отвергает весь конфиг вместе с остальными серверами ---

var (
	keyRe     = regexp.MustCompile(`^[A-Za-z0-9_-]{43}$`)
	shortIDRe = regexp.MustCompile(`^([0-9a-fA-F]{2}){0,8}$`)
	encRe     = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
	presets   = []string{"chrome", "firefox", "safari", "ios", "android", "edge", "360", "qq", "random", "randomized"}
)

func checkReality(key, shortID, sni string) error {
	switch {
	case key == "" || sni == "":
		return errors.New("в Reality-ссылке нет pbk или sni")
	case !keyRe.MatchString(key):
		return errors.New("в ссылке неверный ключ pbk")
	case !shortIDRe.MatchString(shortID):
		return errors.New("в ссылке неверный sid")
	}
	return nil
}

func fingerprint(s string) string {
	if s = strings.ToLower(s); slices.Contains(presets, s) {
		return s
	}
	return "chrome"
}

func spider(s string) string {
	if strings.HasPrefix(s, "/") {
		return s
	}
	return ""
}

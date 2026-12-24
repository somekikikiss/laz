package xray

import (
	"net/netip"
	"os"
	"testing"

	"laz/internal/model"
)

// Загрузка списков и поиск по ним: этим занимаются защита DNS и проверка сайта.
func BenchmarkMatcher(b *testing.B) {
	dir := os.Getenv("LAZ_XRAY_DIR")
	if dir == "" {
		b.Skip("задайте LAZ_XRAY_DIR — папку с xray")
	}
	routes := Routes([]model.Rule{{Action: model.Direct, Value: "domain:example.ru", Enabled: true}}, model.Settings{RuDirect: true})
	m, err := NewMatcher(dir, routes)
	if err != nil {
		b.Fatal(err)
	}
	ips := []netip.Addr{netip.MustParseAddr("1.1.1.1")}
	b.Run("загрузка", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			_, _ = NewMatcher(dir, routes)
		}
	})
	b.Run("поиск", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			m.Match("very.long.name.of.some-foreign-site.com", ips)
		}
	})
}

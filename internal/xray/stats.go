package xray

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net/http"
	"time"

	"laz/internal/geo"
)

// statsHost — вымышленное имя: по нему Xray отдаёт счётчики. Доступны они только через наш SOCKS
// с паролем, отдельного открытого порта нет.
const statsHost = "stats.laz"

// Usage — байты, прошедшие с запуска Xray.
type Usage struct{ Down, Up, DirectDown, DirectUp uint64 }

// Stats читает счётчики Xray по gRPC.
type Stats struct{ client *http.Client }

func (p Probe) Stats() *Stats {
	tr := p.transport(probeUser)
	tr.Protocols = new(http.Protocols)
	tr.Protocols.SetUnencryptedHTTP2(true)
	return &Stats{client: &http.Client{Transport: tr, Timeout: 3 * time.Second}}
}

func (s *Stats) Close() { s.client.CloseIdleConnections() }

func (s *Stats) Usage(ctx context.Context) (u Usage, err error) {
	// Пустой QueryStatsRequest — все счётчики. Перед сообщением gRPC ставит флаг сжатия и длину.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"http://"+statsHost+"/xray.app.stats.command.StatsService/QueryStats", bytes.NewReader(make([]byte, 5)))
	if err != nil {
		return u, err
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("TE", "trailers")
	resp, err := s.client.Do(req)
	if err != nil {
		return u, err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return u, err
	}
	if len(b) < 5 || b[0] != 0 || int(binary.BigEndian.Uint32(b[1:])) != len(b)-5 {
		return u, errors.New("Xray не отдал счётчики: " + resp.Trailer.Get("Grpc-Message"))
	}
	err = geo.Fields(b[5:], func(n int, _ uint64, stat []byte) error {
		if n != 1 {
			return nil
		}
		var name string
		var value uint64
		if err := geo.Fields(stat, func(n int, v uint64, b []byte) error {
			switch n {
			case 1:
				name = string(b)
			case 2:
				value = v
			}
			return nil
		}); err != nil {
			return err
		}
		switch name {
		case "outbound>>>proxy>>>traffic>>>downlink":
			u.Down = value
		case "outbound>>>proxy>>>traffic>>>uplink":
			u.Up = value
		case "outbound>>>direct>>>traffic>>>downlink":
			u.DirectDown = value
		case "outbound>>>direct>>>traffic>>>uplink":
			u.DirectUp = value
		}
		return nil
	})
	return u, err
}

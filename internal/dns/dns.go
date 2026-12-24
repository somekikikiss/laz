// Package dns — посредник DNS на самом компьютере: личные запросы уходят через туннель,
// рабочие и российские — тому DNS-серверу, который был в системе.
package dns

import (
	"context"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/netip"
	"strings"
	"sync"
	"time"
)

// ErrUseSystem означает, что туннеля нет и запрос можно отдать системному DNS.
var ErrUseSystem = errors.New("use system DNS")

type Proxy struct {
	Local  func(name string) bool                              // имя спрашиваем у системного DNS
	Remote func(ctx context.Context, q []byte) ([]byte, error) // запрос через туннель
	System func() []string                                     // адреса системных DNS-серверов
	Seen   func(name string) bool                              // true — проверочный запрос, наружу не отправлять

	udp    net.PacketConn
	tcp    net.Listener
	ctx    context.Context
	cancel context.CancelFunc
}

func (p *Proxy) Start(addr string) (err error) {
	if p.udp, err = net.ListenPacket("udp", addr); err != nil {
		return err
	}
	if p.tcp, err = net.Listen("tcp", p.udp.LocalAddr().String()); err != nil {
		_ = p.udp.Close()
		return err
	}
	p.ctx, p.cancel = context.WithCancel(context.Background())
	slots := make(chan struct{}, 256) // чтобы зависший туннель не накопил запросы без предела
	go func() {
		buf := make([]byte, 65535)
		for {
			n, from, err := p.udp.ReadFrom(buf)
			if p.ctx.Err() != nil {
				return
			}
			if err != nil {
				continue
			}
			q := append([]byte(nil), buf[:n]...)
			select {
			case slots <- struct{}{}:
			default:
				continue
			}
			go func() {
				defer func() { <-slots }()
				if r := p.answer(q, "udp"); r != nil {
					_, _ = p.udp.WriteTo(truncate(q, r), from)
				}
			}()
		}
	}()
	conns := make(chan struct{}, 64) // программа не должна занять службу тысячей соединений
	go func() {
		for {
			c, err := p.tcp.Accept()
			if p.ctx.Err() != nil {
				return
			}
			if err != nil {
				time.Sleep(50 * time.Millisecond)
				continue
			}
			select {
			case conns <- struct{}{}:
			default:
				_ = c.Close()
				continue
			}
			go func() {
				defer func() { _ = c.Close(); <-conns }()
				for {
					_ = c.SetDeadline(time.Now().Add(15 * time.Second))
					q, err := readTCP(c)
					if err != nil {
						return
					}
					r := p.answer(q, "tcp")
					if r == nil || writeTCP(c, r) != nil {
						return
					}
				}
			}()
		}
	}()
	return nil
}

func (p *Proxy) Addr() string { return p.udp.LocalAddr().String() }

func (p *Proxy) Close() {
	p.cancel()
	_ = p.udp.Close()
	_ = p.tcp.Close()
}

func (p *Proxy) answer(q []byte, network string) []byte {
	name, end, ok := question(q)
	if !ok {
		return nil
	}
	if p.Seen != nil && p.Seen(name) {
		return reply(q, end, nxdomain)
	}
	ctx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	if !p.Local(name) {
		r, err := p.Remote(ctx, q)
		if err == nil && len(r) >= 12 {
			if r[3]&15 != nxdomain {
				return r
			}
			// Имени нет в интернете: возможно, оно известно только рабочему DNS.
			if s, err := p.system(ctx, q, network); err == nil && s[3]&15 == 0 {
				return s
			}
			return r
		}
		if !errors.Is(err, ErrUseSystem) {
			return reply(q, end, servfail)
		}
	}
	if r, err := p.system(ctx, q, network); err == nil {
		return r
	}
	return reply(q, end, servfail)
}

func (p *Proxy) system(ctx context.Context, q []byte, network string) ([]byte, error) {
	err := errors.New("нет системного DNS")
	for _, server := range p.System() {
		var r []byte
		if r, err = Exchange(ctx, network, net.JoinHostPort(server, "53"), q); err == nil {
			return r, nil
		}
	}
	return nil, err
}

// Ответ бывает до 64 КБ, поэтому буферы используем повторно.
var buffers = sync.Pool{New: func() any { b := make([]byte, 65535); return &b }}

// Exchange отправляет запрос обычному DNS-серверу.
func Exchange(ctx context.Context, network, server string, q []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	c, err := (&net.Dialer{}).DialContext(ctx, network, server)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	deadline, _ := ctx.Deadline()
	_ = c.SetDeadline(deadline)
	if network == "tcp" {
		if err := writeTCP(c, q); err != nil {
			return nil, err
		}
		r, err := readTCP(c)
		if err == nil && len(r) < 12 {
			err = io.ErrUnexpectedEOF
		}
		return r, err
	}
	if _, err := c.Write(q); err != nil {
		return nil, err
	}
	box := buffers.Get().(*[]byte)
	defer buffers.Put(box)
	buf := *box
	for {
		n, err := c.Read(buf)
		if err != nil {
			return nil, err
		}
		if n >= 12 && buf[0] == q[0] && buf[1] == q[1] { // чужой или запоздалый ответ пропускаем
			return append([]byte(nil), buf[:n]...), nil
		}
	}
}

func readTCP(c io.Reader) ([]byte, error) {
	var size [2]byte
	if _, err := io.ReadFull(c, size[:]); err != nil {
		return nil, err
	}
	b := make([]byte, binary.BigEndian.Uint16(size[:]))
	_, err := io.ReadFull(c, b)
	return b, err
}

func writeTCP(c io.Writer, b []byte) error {
	_, err := c.Write(append(binary.BigEndian.AppendUint16(nil, uint16(len(b))), b...))
	return err
}

const (
	servfail = 2
	nxdomain = 3
)

// question возвращает имя из запроса и место, где кончается вопрос.
func question(q []byte) (name string, end int, ok bool) {
	if len(q) < 12 || q[2]&0x80 != 0 || binary.BigEndian.Uint16(q[4:]) != 1 {
		return "", 0, false
	}
	var labels []string
	i := 12
	for {
		if i >= len(q) {
			return "", 0, false
		}
		n := int(q[i])
		i++
		if n == 0 {
			break
		}
		if n > 63 || i+n > len(q) {
			return "", 0, false
		}
		labels = append(labels, string(q[i:i+n]))
		i += n
	}
	if i+4 > len(q) {
		return "", 0, false
	}
	return strings.ToLower(strings.Join(labels, ".")), i + 4, true
}

// reply собирает ответ без записей с кодом code.
func reply(q []byte, end int, code byte) []byte {
	r := append([]byte(nil), q[:end]...)
	r[2] = 0x80 | q[2]&0x79 // ответ, opcode и RD как в запросе
	r[3] = 0x80 | code
	clear(r[6:12])
	return r
}

// truncate заменяет слишком длинный для UDP ответ на просьбу повторить по TCP.
func truncate(q, r []byte) []byte {
	if len(r) <= 1232 {
		return r
	}
	_, end, _ := question(q)
	t := reply(q, end, 0)
	t[2] |= 2
	return t
}

// QueryA собирает запрос IPv4-адреса.
func QueryA(name string) []byte {
	q := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for label := range strings.SplitSeq(name, ".") {
		q = append(q, byte(len(label)))
		q = append(q, label...)
	}
	return append(q, 0, 0, 1, 0, 1)
}

// ParseA достаёт IPv4-адреса из ответа.
func ParseA(r []byte) (out []netip.Addr) {
	if len(r) < 12 {
		return nil
	}
	i := 12
	skipName := func() bool {
		for i < len(r) {
			switch n := int(r[i]); {
			case n == 0:
				i++
				return true
			case n >= 0xc0:
				i += 2
				return true
			default:
				i += n + 1
			}
		}
		return false
	}
	for range binary.BigEndian.Uint16(r[4:]) {
		if !skipName() {
			return nil
		}
		i += 4
	}
	for range binary.BigEndian.Uint16(r[6:]) {
		if !skipName() || i+10 > len(r) {
			return out
		}
		kind, size := binary.BigEndian.Uint16(r[i:]), int(binary.BigEndian.Uint16(r[i+8:]))
		i += 10
		if i+size > len(r) {
			return out
		}
		if kind == 1 && size == 4 {
			out = append(out, netip.AddrFrom4([4]byte(r[i:i+4])))
		}
		i += size
	}
	return out
}

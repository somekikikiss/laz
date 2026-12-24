// Package geo читает списки доменов и адресов Xray (geosite.dat, geoip.dat).
package geo

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"regexp"
	"slices"
	"strings"
)

var errFormat = errors.New("файл списков повреждён")

// Domains — список доменов.
type Domains struct {
	full, root map[string]struct{}
	keywords   []string
	regexps    []*regexp.Regexp
}

func (d *Domains) Match(name string) bool {
	if _, ok := d.full[name]; ok {
		return true
	}
	for s := name; s != ""; {
		if _, ok := d.root[s]; ok {
			return true
		}
		_, s, _ = strings.Cut(s, ".")
	}
	return slices.ContainsFunc(d.keywords, func(k string) bool { return strings.Contains(name, k) }) ||
		slices.ContainsFunc(d.regexps, func(r *regexp.Regexp) bool { return r.MatchString(name) })
}

// IPs — набор подсетей.
type IPs struct {
	nets    map[netip.Prefix]struct{}
	reverse bool
}

func (s *IPs) Match(a netip.Addr) bool {
	a = a.Unmap()
	for bits := range a.BitLen() + 1 {
		p, _ := a.Prefix(bits)
		if _, ok := s.nets[p]; ok {
			return !s.reverse
		}
	}
	return s.reverse
}

// LoadDomains читает список вида «category-ru» или «google@ads» (только записи с меткой ads).
func LoadDomains(path, list string) (*Domains, error) {
	code, attrs, _ := strings.Cut(list, "@")
	entry, err := find(path, code)
	if err != nil {
		return nil, err
	}
	var want []string
	if attrs != "" {
		want = strings.Split(strings.ToLower(attrs), "@")
	}
	d := &Domains{full: map[string]struct{}{}, root: map[string]struct{}{}}
	err = Fields(entry, func(n int, _ uint64, b []byte) error {
		if n != 2 {
			return nil
		}
		var kind uint64
		var value string
		var have []string
		if err := Fields(b, func(n int, v uint64, b []byte) error {
			switch n {
			case 1:
				kind = v
			case 2:
				value = strings.ToLower(string(b))
			case 3:
				return Fields(b, func(n int, _ uint64, b []byte) error {
					if n == 1 {
						have = append(have, strings.ToLower(string(b)))
					}
					return nil
				})
			}
			return nil
		}); err != nil {
			return err
		}
		for _, w := range want {
			if !slices.Contains(have, w) {
				return nil
			}
		}
		switch kind {
		case 0:
			d.keywords = append(d.keywords, value)
		case 1:
			r, err := regexp.Compile(value)
			if err != nil {
				return err
			}
			d.regexps = append(d.regexps, r)
		case 2:
			d.root[value] = struct{}{}
		case 3:
			d.full[value] = struct{}{}
		}
		return nil
	})
	return d, err
}

// LoadIPs читает список вида «ru» или «!ru» (всё, кроме него).
func LoadIPs(path, list string) (*IPs, error) {
	code, not := strings.CutPrefix(list, "!")
	entry, err := find(path, code)
	if err != nil {
		return nil, err
	}
	s := &IPs{nets: map[netip.Prefix]struct{}{}}
	err = Fields(entry, func(n int, v uint64, b []byte) error {
		if n == 3 {
			s.reverse = v != 0
		}
		if n != 2 {
			return nil
		}
		var ip []byte
		var bits uint64
		if err := Fields(b, func(n int, v uint64, b []byte) error {
			switch n {
			case 1:
				ip = b
			case 2:
				bits = v
			}
			return nil
		}); err != nil {
			return err
		}
		a, ok := netip.AddrFromSlice(ip)
		if !ok || bits > uint64(a.BitLen()) {
			return errFormat
		}
		s.nets[netip.PrefixFrom(a, int(bits)).Masked()] = struct{}{}
		return nil
	})
	if not {
		s.reverse = !s.reverse
	}
	return s, err
}

const maxEntry = 64 << 20

// find возвращает запись со списком code. Файл — protobuf: повторяющееся поле 1, внутри первое поле — имя.
// Чужие записи пропускаем, не загружая: весь файл занял бы в памяти десятки мегабайт.
func find(path, code string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := bufio.NewReaderSize(f, 64<<10)
	for {
		tag, err := binary.ReadUvarint(r)
		if errors.Is(err, io.EOF) {
			return nil, fmt.Errorf("нет списка %q", code)
		}
		size, serr := binary.ReadUvarint(r)
		if err != nil || serr != nil || tag != 1<<3|2 || size > maxEntry {
			return nil, errFormat
		}
		// Имя: метка поля, длина до 127 и сам текст.
		head, err := r.Peek(int(min(size, 129)))
		if err != nil || len(head) < 2 || head[0] != 1<<3|2 || head[1] > 127 || len(head) < 2+int(head[1]) {
			return nil, errFormat
		}
		if strings.EqualFold(string(head[2:2+head[1]]), code) {
			entry := make([]byte, size)
			if _, err := io.ReadFull(r, entry); err != nil {
				return nil, errFormat
			}
			return entry, nil
		}
		if _, err := r.Discard(int(size)); err != nil {
			return nil, errFormat
		}
	}
}

// Fields обходит поля одного сообщения protobuf.
func Fields(b []byte, f func(num int, v uint64, data []byte) error) error {
	for len(b) > 0 {
		tag, n := binary.Uvarint(b)
		if n <= 0 {
			return errFormat
		}
		b = b[n:]
		var v uint64
		var data []byte
		switch tag & 7 {
		case 0:
			if v, n = binary.Uvarint(b); n <= 0 {
				return errFormat
			}
			b = b[n:]
		case 2:
			size, n := binary.Uvarint(b)
			if n <= 0 || size > uint64(len(b)-n) {
				return errFormat
			}
			data, b = b[n:n+int(size)], b[n+int(size):]
		default:
			return errFormat
		}
		if err := f(int(tag>>3), v, data); err != nil {
			return err
		}
	}
	return nil
}

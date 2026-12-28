package run

import (
	"encoding/binary"
	"net/netip"
	"strings"
	"time"
)

const (
	dnsA     uint16 = 1
	dnsCNAME uint16 = 5
	dnsAAAA  uint16 = 28
)

var wire = binary.BigEndian

func validLabel(s string) bool {
	if len(s) < 1 || len(s) > 63 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// RFC 8484 uses HTTP to correlate a reply with its request. ID zero
// also allows independent clients to reuse cached answers.
func dnsQuestion(name string, typ uint16) ([]byte, error) {
	if len(name) > 253 || typ != dnsA && typ != dnsAAAA {
		return nil, errDoH
	}
	raw := []byte{0, 0, 1, 0, 0, 1, 0, 0, 0, 0, 0, 0}
	for _, label := range strings.Split(name, ".") {
		if !validLabel(label) {
			return nil, errDoH
		}
		raw = append(raw, byte(len(label)))
		raw = append(raw, label...)
	}
	raw = append(raw, 0)
	raw = wire.AppendUint16(raw, typ)
	return wire.AppendUint16(raw, 1), nil
}

// Accept only backward compression references. Bound all pointer walks,
// expanded name size, and record counts before allocating any lists.
func dnsName(data []byte, start int) (string, int, error) {
	var b strings.Builder
	next := -1
	offset := start
	for i := 0; i < 160; i++ {
		if offset < 12 || offset >= len(data) {
			return "", 0, errDoH
		}
		n := int(data[offset])
		if n&0xc0 == 0xc0 {
			if offset+1 >= len(data) {
				return "", 0, errDoH
			}
			p := (n&63)<<8 | int(data[offset+1])
			if p >= offset {
				return "", 0, errDoH
			}
			if next < 0 {
				next = offset + 2
			}
			offset = p
			continue
		}
		offset++
		if n == 0 {
			if next < 0 {
				next = offset
			}
			return strings.ToLower(b.String()), next, nil
		}
		if n > 63 || n > len(data)-offset {
			return "", 0, errDoH
		}
		label := string(data[offset : offset+n])
		if !validLabel(label) {
			return "", 0, errDoH
		}
		if b.Len() > 0 {
			b.WriteByte('.')
		}
		b.WriteString(label)
		if b.Len() > 253 {
			return "", 0, errDoH
		}
		offset += n
	}
	return "", 0, errDoH
}

type answer struct {
	ips   []netip.Addr
	alias string
	ttl   time.Duration
}

func parseDNS(data []byte, host string, typ uint16) (answer, error) {
	if len(data) < 12 || len(data) > 65535 || wire.Uint16(data) != 0 || wire.Uint16(data[4:]) != 1 {
		return answer{}, errDoH
	}
	flags := wire.Uint16(data[2:])
	rc := flags & 15
	if flags&0xfa40 != 0x8000 || rc != 0 && rc != 3 {
		return answer{}, errDoH
	}
	n := int(wire.Uint16(data[6:]))
	authorities := int(wire.Uint16(data[8:]))
	count := n + authorities + int(wire.Uint16(data[10:]))
	if count > 256 {
		return answer{}, errDoH
	}
	q, pos, e := dnsName(data, 12)
	if e != nil || q != host || pos+4 > len(data) || wire.Uint16(data[pos:]) != typ || wire.Uint16(data[pos+2:]) != 1 {
		return answer{}, errDoH
	}
	pos += 4
	aliases := map[string]string{}
	records := map[string][]netip.Addr{}
	ttl := 30 * time.Second
	for i := 0; i < count; i++ {
		owner, idx, err := dnsName(data, pos)
		if err != nil || idx+10 > len(data) {
			return answer{}, errDoH
		}
		kind, class := wire.Uint16(data[idx:]), wire.Uint16(data[idx+2:])
		size := int(wire.Uint16(data[idx+8:]))
		start := idx + 10
		pos = start + size
		if pos > len(data) {
			return answer{}, errDoH
		}
		if i >= n {
			continue
		}
		if class != 1 || owner == "" {
			return answer{}, errDoH
		}
		ttl = min(ttl, time.Duration(wire.Uint32(data[idx+4:]))*time.Second)
		switch kind {
		case dnsCNAME:
			target, end, err := dnsName(data, start)
			if err != nil || end != pos || target == "" || aliases[owner] != "" {
				return answer{}, errDoH
			}
			aliases[owner] = target
		case dnsA, dnsAAAA:
			if kind != typ {
				continue
			}
			if kind == dnsA && size != 4 || kind == dnsAAAA && size != 16 {
				return answer{}, errDoH
			}
			addr, ok := netip.AddrFromSlice(data[start:pos])
			if !ok {
				return answer{}, errDoH
			}
			records[owner] = append(records[owner], addr)
		}
	}
	if pos != len(data) {
		return answer{}, errDoH
	}
	if rc == 3 {
		return answer{}, nil
	}
	name := host
	for i := 0; i <= 12; i++ {
		next := aliases[name]
		if next == "" {
			if addrs := records[name]; len(addrs) > 0 {
				return answer{ips: addrs, ttl: ttl}, nil
			}
			if name != host {
				return answer{alias: name, ttl: ttl}, nil
			}
			return answer{}, nil
		}
		if len(records[name]) > 0 {
			return answer{}, errDoH
		}
		name = next
	}
	return answer{}, errDoH
}

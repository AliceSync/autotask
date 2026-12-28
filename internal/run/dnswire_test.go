package run

import (
	"net/netip"
	"testing"
	"time"
)

func dnsReply(q []byte, ip string) []byte {
	data := append([]byte(nil), q...)
	data[2], data[3] = 0x81, 0x80
	if ip == "" {
		return data
	}
	data[7] = 1
	addr := netip.MustParseAddr(ip).AsSlice()
	typ := byte(1)
	if len(addr) == 16 {
		typ = 28
	}
	data = append(data, 192, 12, 0, typ, 0, 1, 0, 0, 0, 10, 0, byte(len(addr)))
	return append(data, addr...)
}
func TestDNSAnswer(t *testing.T) {
	host := "asset.invalid"
	q, _ := dnsQuestion(host, dnsA)
	reply := dnsReply(q, "127.0.0.1")
	v, e := parseDNS(reply, host, dnsA)
	if e != nil || len(v.ips) != 1 || v.ips[0].String() != "127.0.0.1" || v.ttl != 10*time.Second {
		t.Fatal(v, e)
	}
	for i := 0; i < len(reply); i++ {
		if _, e := parseDNS(reply[:i], host, dnsA); e == nil {
			t.Fatal(i)
		}
	}
	for _, mutate := range []func([]byte){
		func(b []byte) { b[0] = 1 }, func(b []byte) { b[2] = 0 }, func(b []byte) { b[2] |= 2 }, func(b []byte) { b[3] |= 2 }, func(b []byte) { b[5] = 2 }, func(b []byte) { b[13] = 'a' + 1 }, func(b []byte) { b[len(q)] = 192; b[len(q)+1] = byte(len(q)) }, func(b []byte) { b[len(q)+11] = 17 },
	} {
		b := append([]byte(nil), reply...)
		mutate(b)
		if _, e := parseDNS(b, host, dnsA); e == nil {
			t.Error("invalid DNS response accepted")
		}
	}
	c := dnsReply(q, "")
	c[7] = 2
	c = append(c, 192, 12, 0, 5, 0, 1, 0, 0, 0, 3, 0, 6, 3, 'c', 'd', 'n', 192, 18)
	c = append(c, 192, byte(len(q)+12), 0, 1, 0, 1, 0, 0, 0, 20, 0, 4, 127, 0, 0, 2)
	if v, e := parseDNS(c, host, dnsA); e != nil || len(v.ips) != 1 || v.ips[0].String() != "127.0.0.2" || v.ttl != 3*time.Second {
		t.Fatal(v, e)
	}
	for _, bad := range []string{"x..test", ".", "-bad/", "localhost#", "#", "{{}}", "name:443"} {
		if _, e := dnsQuestion(bad, dnsA); e == nil {
			t.Fatal(bad)
		}
	}
}
func FuzzDNSReply(f *testing.F) {
	q, _ := dnsQuestion("sample.invalid", dnsA)
	f.Add(dnsReply(q, "127.0.0.1"))
	f.Add(q)
	f.Add([]byte{0, 0, 0})
	f.Fuzz(func(t *testing.T, data []byte) {
		v, e := parseDNS(data, "sample.invalid", dnsA)
		if e == nil {
			for _, ip := range v.ips {
				if !ip.Is4() {
					t.Fatal("wrong family")
				}
			}
		}
	})
}

package pfstate

import (
	"net"
	"testing"
	"time"
)

const sampleOPNsense26Dump = `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:12:45, expires in 00:00:58, 1520:1498 pkts, 412000:398000 bytes, rule 142
   id: 0100000067a1b2c3 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:54122 (192.168.10.50:54122) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   [182341234 + 65536] wscale 7  [298765432 + 65536] wscale 7
   age 1d 02:04:12, expires in 23:59:58, 120:98 pkts, 18400:145000 bytes, rule 142, allow-opts
   id: 0100000067a1b2c8 creatorid: 9f8e7d6c gateway: 10.250.0.1
   origif: igb1
wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 12
   id: 0100000067a1b2c6 creatorid: 9f8e7d6c gateway: 10.250.0.1
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 04:15:00, expires in 00:00:59, 98000:97500 pkts, 12000000:11500000 bytes, rule 5
   id: 0100000067a1b2c9 creatorid: 9f8e7d6c
all tcp 192.168.10.50:443 (198.51.100.5:443) <- 203.0.113.10:54321       ESTABLISHED:ESTABLISHED
   age 00:05:12, expires in 23:59:59, 45:32 pkts, 8192:4096 bytes, rule 88
   id: 0200000067a1b2ca creatorid: 9f8e7d6c
igb0 tcp 2001:db8::1[443] <- 2001:db8::2[55120]       ESTABLISHED:ESTABLISHED
   age 00:01:00, expires in 23:59:00, 10:12 pkts, 1000:2000 bytes, rule 90
   id: 0300000067a1b2cb creatorid: 9f8e7d6c gateway: fe80::1%igb0
wg1 esp 10.250.1.2 -> 10.250.1.1       SINGLE:NO_TRAFFIC
   age 00:02:30, expires in 00:05:00, 20:0 pkts, 2400:0 bytes, rule 77
   id: 0400000067a1b2cc creatorid: 9f8e7d6c
`

func TestParseOPNsense26Dump(t *testing.T) {
	states := Parse(sampleOPNsense26Dump)
	if len(states) != 7 {
		t.Fatalf("expected 7 states, got %d", len(states))
	}

	// 1. UDP with SNAT + gateway
	s0 := states[0]
	if s0.Interface != "wg0" || s0.Protocol != "udp" || s0.Direction != "->" {
		t.Errorf("unexpected header for s0: %+v", s0)
	}
	if !s0.SrcIP.Equal(net.ParseIP("10.250.0.2")) || s0.SrcPort != 51420 {
		t.Errorf("unexpected src for s0: %v:%d", s0.SrcIP, s0.SrcPort)
	}
	if !s0.OrigSrcIP.Equal(net.ParseIP("192.168.10.50")) || s0.OrigSrcPort != 5060 {
		t.Errorf("unexpected origSrc for s0: %v:%d", s0.OrigSrcIP, s0.OrigSrcPort)
	}
	if !s0.DstIP.Equal(net.ParseIP("10.0.10.20")) || s0.DstPort != 5060 {
		t.Errorf("unexpected dst for s0: %v:%d", s0.DstIP, s0.DstPort)
	}
	if s0.StateDesc != "MULTIPLE:MULTIPLE" {
		t.Errorf("unexpected StateDesc: %q", s0.StateDesc)
	}
	if s0.Age != 12*time.Minute+45*time.Second {
		t.Errorf("unexpected Age: %v", s0.Age)
	}
	if s0.ExpiresIn != 58*time.Second {
		t.Errorf("unexpected ExpiresIn: %v", s0.ExpiresIn)
	}
	if s0.PktsIn != 1520 || s0.PktsOut != 1498 || s0.BytesIn != 412000 || s0.BytesOut != 398000 {
		t.Errorf("unexpected counters: pkts=%d:%d bytes=%d:%d", s0.PktsIn, s0.PktsOut, s0.BytesIn, s0.BytesOut)
	}
	if s0.Rule != 142 || s0.ID != "0100000067a1b2c3" || s0.CreatorID != "9f8e7d6c" {
		t.Errorf("unexpected metadata: rule=%d id=%q creator=%q", s0.Rule, s0.ID, s0.CreatorID)
	}
	if !s0.Gateway.Equal(net.ParseIP("10.250.0.1")) {
		t.Errorf("unexpected gateway: %v", s0.Gateway)
	}

	// 2. TCP with 5 lines (wscale + 1d age + origif)
	s1 := states[1]
	expectedAge := 24*time.Hour + 2*time.Hour + 4*time.Minute + 12*time.Second
	if s1.Age != expectedAge {
		t.Errorf("expected s1 age %v, got %v", expectedAge, s1.Age)
	}
	if s1.OrigIf != "igb1" {
		t.Errorf("expected OrigIf igb1, got %q", s1.OrigIf)
	}
	if s1.ID != "0100000067a1b2c8" {
		t.Errorf("unexpected s1 ID: %q", s1.ID)
	}

	// 3. ICMP
	s2 := states[2]
	if s2.Protocol != "icmp" || s2.SrcPort != 12345 || s2.DstPort != 8 {
		t.Errorf("unexpected icmp state: %+v", s2)
	}

	// 4. WAN WireGuard UDP
	s3 := states[3]
	if s3.Interface != "igb0" || s3.SrcPort != 51820 || s3.DstPort != 51820 || s3.Gateway != nil {
		t.Errorf("unexpected wg udp state: %+v", s3)
	}

	// 5. Inbound RDR
	s4 := states[4]
	if s4.Direction != "<-" || !s4.OrigSrcIP.Equal(net.ParseIP("198.51.100.5")) || s4.OrigSrcPort != 443 {
		t.Errorf("unexpected inbound RDR state: %+v", s4)
	}

	// 6. IPv6 with bracket port and gateway zone
	s5 := states[5]
	if !s5.SrcIP.Equal(net.ParseIP("2001:db8::1")) || s5.SrcPort != 443 {
		t.Errorf("unexpected ipv6 src: %v:%d", s5.SrcIP, s5.SrcPort)
	}
	if !s5.DstIP.Equal(net.ParseIP("2001:db8::2")) || s5.DstPort != 55120 {
		t.Errorf("unexpected ipv6 dst: %v:%d", s5.DstIP, s5.DstPort)
	}
	if !s5.Gateway.Equal(net.ParseIP("fe80::1")) {
		t.Errorf("unexpected ipv6 gateway: %v", s5.Gateway)
	}

	// 7. Protocol without port (esp)
	s6 := states[6]
	if s6.Protocol != "esp" || !s6.SrcIP.Equal(net.ParseIP("10.250.1.2")) || s6.SrcPort != 0 || !s6.DstIP.Equal(net.ParseIP("10.250.1.1")) {
		t.Errorf("unexpected esp state: %+v", s6)
	}
}

func TestParseEmptyAndMalformed(t *testing.T) {
	if got := Parse(""); len(got) != 0 {
		t.Fatalf("expected 0 states for empty input, got %d", len(got))
	}
	malformed := "   orphan indented line\nnot a valid state\nwg0 udp bad -> bad\n"
	if got := Parse(malformed); len(got) != 0 {
		t.Fatalf("expected 0 states for malformed input, got %d", len(got))
	}
}

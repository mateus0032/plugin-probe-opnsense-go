package pfstate

import (
	"net"
	"testing"
	"time"
)

func TestSelectStates_FailoverKillAndSafetyWhitelist(t *testing.T) {
	dump := `
wg0 udp 10.250.0.2:51420 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:12:45, expires in 00:00:58, 1520:1498 pkts, 412000:398000 bytes, rule 142
   id: 0100000000000001 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:54122 (192.168.10.50:54122) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:04:12, expires in 23:59:58, 120:98 pkts, 18400:145000 bytes, rule 142
   id: 0100000000000002 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 icmp 10.250.0.2:12345 -> 10.250.0.1:8       0:0
   age 00:00:03, expires in 00:00:07, 5:5 pkts, 420:420 bytes, rule 12
   id: 0100000000000003 creatorid: 9f8e7d6c gateway: 10.250.0.1
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 04:15:00, expires in 00:00:59, 98000:97500 pkts, 12000000:11500000 bytes, rule 5
   id: 0100000000000004 creatorid: 9f8e7d6c
wg0 udp 10.250.0.2:51820 -> 10.250.0.1:51820       MULTIPLE:MULTIPLE
   age 01:00:00, expires in 00:00:59, 500:500 pkts, 60000:60000 bytes, rule 6
   id: 0100000000000005 creatorid: 9f8e7d6c
wg1 udp 10.250.1.2:40000 (192.168.10.51:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:55, 100:100 pkts, 12000:12000 bytes, rule 143
   id: 0100000000000006 creatorid: 9f8e7d6c gateway: 10.250.1.1
all tcp 10.250.0.2:60001 (192.168.10.99:60001) -> 10.0.10.50:3389       ESTABLISHED:ESTABLISHED
   age 00:03:00, expires in 23:59:59, 80:70 pkts, 10000:20000 bytes, rule 142
   id: 0100000000000007 creatorid: 9f8e7d6c gateway: 10.250.0.1
wg0 tcp 10.250.0.2:55555 (192.168.99.10:55555) -> 10.0.10.99:22       ESTABLISHED:ESTABLISHED
   age 00:10:00, expires in 23:59:59, 40:40 pkts, 4000:4000 bytes, rule 142
   id: 0100000000000008 creatorid: 9f8e7d6c gateway: 10.250.0.1
`

	states := Parse(dump)
	if len(states) != 8 {
		t.Fatalf("expected 8 parsed states, got %d", len(states))
	}

	target := TunnelTarget{
		GatewayName: "WG_FIBRA_GW",
		Interface:   "wg0",
		LocalIP:     net.ParseIP("10.250.0.2"),
		RemoteIP:    net.ParseIP("10.250.0.1"),
	}

	res := SelectStates(states, target, FilterOptions{
		Policy:         PolicyFailoverKill,
		ProtectedPorts: []uint16{51820, 51821},
		ProtectedIPs:   []net.IP{net.ParseIP("192.168.99.10")},
	})

	// Esperados em Matched:
	// - id ...0001 (wg0 udp SIP)
	// - id ...0002 (wg0 tcp 443)
	// - id ...0007 (all tcp RDP com LocalIP 10.250.0.2)
	if len(res.Matched) != 3 {
		t.Fatalf("expected 3 matched states, got %d: %+v", len(res.Matched), res.Matched)
	}
	wantMatched := map[string]bool{
		"0100000000000001": true,
		"0100000000000002": true,
		"0100000000000007": true,
	}
	for _, st := range res.Matched {
		if !wantMatched[st.ID] {
			t.Errorf("unexpected matched state: %s", st)
		}
	}

	// Esperados em Protected (pertencem a wg0 mas salvos pela whitelist):
	// - id ...0003 (ICMP para RemoteIP 10.250.0.1)
	// - id ...0005 (porta protegida 51820)
	// - id ...0008 (IP de gerência protegido 192.168.99.10)
	if len(res.Protected) != 3 {
		t.Fatalf("expected 3 protected states, got %d: %+v", len(res.Protected), res.Protected)
	}
}

func TestSelectStates_FailbackUDPOnlyAndMinAge(t *testing.T) {
	dump := `
wg1 udp 10.250.1.2:40001 (192.168.10.50:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:05:00, expires in 00:00:55, 500:500 pkts, 60000:60000 bytes, rule 143
   id: 0200000000000001 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 udp 10.250.1.2:40002 (192.168.10.51:5060) -> 10.0.10.20:5060       MULTIPLE:MULTIPLE
   age 00:00:20, expires in 00:00:55, 5:5 pkts, 600:600 bytes, rule 143
   id: 0200000000000002 creatorid: 9f8e7d6c gateway: 10.250.1.1
wg1 tcp 10.250.1.2:40003 (192.168.10.52:54321) -> 10.0.10.30:443       ESTABLISHED:ESTABLISHED
   age 00:10:00, expires in 23:59:55, 900:900 pkts, 100000:200000 bytes, rule 143
   id: 0200000000000003 creatorid: 9f8e7d6c gateway: 10.250.1.1
`
	states := Parse(dump)
	target := TunnelTarget{
		GatewayName: "WG_STARLINK_GW",
		Interface:   "wg1",
		LocalIP:     net.ParseIP("10.250.1.2"),
		RemoteIP:    net.ParseIP("10.250.1.1"),
	}

	res := SelectStates(states, target, FilterOptions{
		Policy: PolicyFailbackUDP,
		MinAge: 2 * time.Minute,
	})

	if len(res.Matched) != 1 || res.Matched[0].ID != "0200000000000001" {
		t.Fatalf("expected only old UDP state 0200000000000001, got %+v", res.Matched)
	}
}

func TestSelectStates_PolicyNoneAndWANProtection(t *testing.T) {
	dump := `
igb0 tcp 10.250.0.2:12345 -> 1.1.1.1:443       ESTABLISHED:ESTABLISHED
   age 00:05:00, expires in 23:59:55, 10:10 pkts, 1000:1000 bytes, rule 10
   id: 0300000000000001 creatorid: 9f8e7d6c
`
	states := Parse(dump)
	target := TunnelTarget{
		Interface: "wg0",
		LocalIP:   net.ParseIP("10.250.0.2"),
	}

	// Mesmo que o IP coincida, o estado pertence explicitamente à WAN igb0 e nunca deve ser selecionado.
	res := SelectStates(states, target, FilterOptions{Policy: PolicyFailoverKill})
	if len(res.Matched) != 0 {
		t.Fatalf("WAN interface state should never match wg0 target, got %+v", res.Matched)
	}

	// PolicyNone nunca seleciona nada.
	resNone := SelectStates(states, TunnelTarget{Interface: "igb0"}, FilterOptions{Policy: PolicyNone})
	if len(resNone.Matched) != 0 {
		t.Fatalf("PolicyNone should never match anything, got %+v", resNone.Matched)
	}
}

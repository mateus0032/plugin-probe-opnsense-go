package symmetry

import (
	"bytes"
	"context"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/mateus0032/probelink-opnsense-go/internal/pfstate"
)

type stubCollector struct {
	cfgXML   string
	ifconfig string
	nat      string
	rules    string
	tables   map[string][]string
	wgShow   string
	states   []pfstate.PFState
}

func (s stubCollector) ReadConfigXML() ([]byte, error)                 { return []byte(s.cfgXML), nil }
func (s stubCollector) Ifconfig(_ context.Context) (string, error)     { return s.ifconfig, nil }
func (s stubCollector) PfctlNAT(_ context.Context) (string, error)     { return s.nat, nil }
func (s stubCollector) PfctlRules(_ context.Context) (string, error)   { return s.rules, nil }
func (s stubCollector) PfctlTable(_ context.Context, name string) ([]string, error) {
	return s.tables[name], nil
}
func (s stubCollector) WGShow(_ context.Context) (string, error) { return s.wgShow, nil }
func (s stubCollector) ListPFStates(_ context.Context) ([]pfstate.PFState, error) {
	return s.states, nil
}

const baseConfigXML = `<?xml version="1.0"?>
<opnsense>
  <interfaces>
    <wan><enable>1</enable><if>igb0</if><ipaddr>203.0.113.2</ipaddr><subnet>24</subnet><gateway>WAN_FIBRA_GW</gateway></wan>
    <opt1><enable>1</enable><if>igb1</if><ipaddr>198.51.100.2</ipaddr><subnet>24</subnet><gateway>STARLINK_GW</gateway></opt1>
    <lan><enable>1</enable><descr>LAN</descr><if>igb2</if><ipaddr>192.168.10.1</ipaddr><subnet>24</subnet></lan>
    <opt2><enable>1</enable><descr>VLAN_VOIP</descr><if>vlan20</if><ipaddr>192.168.20.1</ipaddr><subnet>24</subnet></opt2>
    <opt3><enable>1</enable><descr>WG_FIBRA</descr><if>wg0</if><ipaddr>10.250.0.2</ipaddr><subnet>30</subnet></opt3>
    <opt4><enable>1</enable><descr>WG_STARLINK</descr><if>wg1</if><ipaddr>10.250.1.2</ipaddr><subnet>30</subnet></opt4>
  </interfaces>
</opnsense>`

const baseWGShow = `interface: wg0
  public key: AAA=
  listening port: 51820

peer: BBB=
  endpoint: 198.51.100.10:51820
  allowed ips: 0.0.0.0/0

interface: wg1
  public key: CCC=
  listening port: 51821

peer: DDD=
  endpoint: 198.51.100.11:51821
  allowed ips: 0.0.0.0/0
`

const healthyNAT = `
nat on wg0 inet from <SNAT_LANS> to any -> (wg0:0) port 1024:65535
nat on wg1 inet from <SNAT_LANS> to any -> (wg1:0) port 1024:65535
`

const healthyRules = `
pass in quick on wg0 reply-to (wg0 10.250.0.1) inet all flags S/SA keep state
pass in quick on wg1 reply-to (wg1 10.250.1.1) inet all flags S/SA keep state
pass out quick route-to (igb0 203.0.113.1) inet proto udp from any to 198.51.100.10 port = 51820 keep state
block drop out quick on igb1 inet proto udp from any to 198.51.100.10 port = 51820
pass out quick route-to (igb1 198.51.100.1) inet proto udp from any to 198.51.100.11 port = 51821 keep state
block drop out quick on igb0 inet proto udp from any to 198.51.100.11 port = 51821
`

const healthyStates = `
igb0 udp 203.0.113.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 01:00:00, expires in 00:00:59, 5000:5000 pkts, 600000:600000 bytes, rule 5
   id: 0100000000000001 creatorid: 9f8e7d6c
igb1 udp 198.51.100.2:51821 -> 198.51.100.11:51821       MULTIPLE:MULTIPLE
   age 01:00:00, expires in 00:00:59, 5000:5000 pkts, 600000:600000 bytes, rule 6
   id: 0100000000000002 creatorid: 9f8e7d6c
`

func TestAuditor_AllHealthy(t *testing.T) {
	col := stubCollector{
		cfgXML: baseConfigXML,
		nat:    healthyNAT,
		rules:  healthyRules,
		tables: map[string][]string{
			"SNAT_LANS": {"192.168.10.0/24", "192.168.20.0/24"},
		},
		wgShow: baseWGShow,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}
	if rep.OverallStatus != SeverityOK || rep.ErrorCount != 0 || rep.WarnCount != 0 || rep.OKCount != 4 {
		t.Fatalf("expected all 4 checks OK, got: %+v", rep)
	}
}

func TestAuditor_DetectsNewVLANMissingFromSNAT(t *testing.T) {
	// Critério de conclusão Fase 4: cria VLAN_TESTE (192.168.50.0/24) fora do alias SNAT_LANS.
	cfgWithExtraVLAN := strings.Replace(baseConfigXML,
		"</interfaces>",
		`  <opt5><enable>1</enable><descr>VLAN_TESTE</descr><if>vlan50</if><ipaddr>192.168.50.1</ipaddr><subnet>24</subnet></opt5>
  </interfaces>`,
		1,
	)

	col := stubCollector{
		cfgXML: cfgWithExtraVLAN,
		nat:    healthyNAT,
		rules:  healthyRules,
		tables: map[string][]string{
			"SNAT_LANS": {"192.168.10.0/24", "192.168.20.0/24"},
		},
		wgShow: baseWGShow,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}
	if rep.OverallStatus != SeverityError || rep.ErrorCount != 1 {
		t.Fatalf("expected ERROR for missing VLAN in SNAT, got: %+v", rep)
	}
	snat := rep.Checks[0]
	if snat.ID != "snat_coverage" || snat.Status != SeverityError {
		t.Fatalf("unexpected snat check: %+v", snat)
	}
	joined := strings.Join(snat.Details, "\n")
	if !strings.Contains(joined, "192.168.50.0/24") || !strings.Contains(joined, "VLAN_TESTE") {
		t.Fatalf("expected missing subnet 192.168.50.0/24 in details, got: %s", joined)
	}
}

func TestAuditor_DetectsMissingReplyToPinningAndTunnelLeak(t *testing.T) {
	brokenRules := `
pass in quick on wg0 reply-to (wg0 10.250.0.1) inet all flags S/SA keep state
pass in quick on WireGuard inet all flags S/SA keep state
pass out quick route-to (igb0 203.0.113.1) inet proto udp from any to 198.51.100.10 port = 51820 keep state
`
	// wg0 está pinned para igb0, mas o estado UDP está vazando pela Starlink (igb1)!
	leakingStates := `
igb1 udp 198.51.100.2:51820 -> 198.51.100.10:51820       MULTIPLE:MULTIPLE
   age 00:10:00, expires in 00:00:59, 500:500 pkts, 60000:60000 bytes, rule 5
   id: 0100000000000999 creatorid: 9f8e7d6c
`
	col := stubCollector{
		cfgXML: baseConfigXML,
		nat:    healthyNAT,
		rules:  brokenRules,
		tables: map[string][]string{
			"SNAT_LANS": {"192.168.10.0/24", "192.168.20.0/24"},
		},
		wgShow: baseWGShow,
		states: pfstate.Parse(leakingStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}

	// Esperado:
	// - snat_coverage: OK
	// - reply_to_opt: ERROR (wg1 sem reply-to, dependendo do grupo WireGuard)
	// - wan_pinning_antileak: WARN (wg0 sem Anti-Leak, wg1 sem Pinning/Anti-Leak)
	// - tunnel_leak: ERROR (wg0 vazando por igb1 em vez de igb0)
	if rep.OverallStatus != SeverityError || rep.ErrorCount != 2 || rep.WarnCount != 1 || rep.OKCount != 1 {
		t.Fatalf("unexpected audit summary: %+v", rep)
	}
	if rep.Checks[1].Status != SeverityError || !strings.Contains(strings.Join(rep.Checks[1].Details, " "), "WireGuard") {
		t.Errorf("expected reply_to_opt ERROR mentioning WireGuard group, got: %+v", rep.Checks[1])
	}
	if rep.Checks[2].Status != SeverityWarn {
		t.Errorf("expected wan_pinning_antileak WARN, got: %+v", rep.Checks[2])
	}
	if rep.Checks[3].Status != SeverityError || !strings.Contains(strings.Join(rep.Checks[3].Details, " "), "igb1") {
		t.Errorf("expected tunnel_leak ERROR mentioning igb1, got: %+v", rep.Checks[3])
	}
}

func TestAuditor_IgnoresRoadWarriorAndExcludedInterfaces(t *testing.T) {
	// wg0 tem gateway (site-to-site); wg4 é road-warrior (celular/notebook, sem gateway e sem endpoint).
	cfgWithRoadWarrior := `<?xml version="1.0"?>
<opnsense>
  <interfaces>
    <wan><enable>1</enable><if>igb0</if><ipaddr>203.0.113.2</ipaddr><subnet>24</subnet><gateway>WAN_FIBRA_GW</gateway></wan>
    <lan><enable>1</enable><descr>LAN</descr><if>igb2</if><ipaddr>192.168.10.1</ipaddr><subnet>24</subnet></lan>
    <opt3><enable>1</enable><descr>WG_FIBRA</descr><if>wg0</if><ipaddr>10.250.0.2</ipaddr><subnet>30</subnet></opt3>
    <opt9><enable>1</enable><descr>WG_ROADWARRIOR</descr><if>wg4</if><ipaddr>10.250.99.1</ipaddr><subnet>24</subnet></opt9>
  </interfaces>
  <gateways>
    <gateway_item><interface>opt3</interface><name>WG_FIBRA_GW</name></gateway_item>
  </gateways>
</opnsense>`

	wgShowWithRoadWarrior := `interface: wg0
  public key: AAA=
  listening port: 51820

peer: BBB=
  endpoint: 198.51.100.10:51820

interface: wg4
  public key: RRR=
  listening port: 51824
`
	col := stubCollector{
		cfgXML: cfgWithRoadWarrior,
		nat:    `nat on wg0 inet from <SNAT_LANS> to any -> (wg0:0) port 1024:65535`,
		rules: `
pass in quick on wg0 reply-to (wg0 10.250.0.1) inet all flags S/SA keep state
pass out quick route-to (igb0 203.0.113.1) inet proto udp from any to 198.51.100.10 port = 51820 keep state
block drop out quick on igb1 inet proto udp from any to 198.51.100.10 port = 51820
`,
		tables: map[string][]string{"SNAT_LANS": {"192.168.10.0/24"}},
		wgShow: wgShowWithRoadWarrior,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	aud.Options = Options{OnlyGatewayTunnels: true}

	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}
	if rep.OverallStatus != SeverityOK || rep.ErrorCount != 0 || rep.WarnCount != 0 {
		t.Fatalf("expected road-warrior wg4 to be ignored automatically, got: %+v", rep)
	}

	// Mesmo com OnlyGatewayTunnels=false, se wg4 estiver em IgnoredInterfaces deve continuar OK.
	aud.Options = Options{OnlyGatewayTunnels: false, IgnoredInterfaces: []string{"wg4"}}
	rep2, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce #2 error: %v", err)
	}
	if rep2.OverallStatus != SeverityOK {
		t.Fatalf("expected ignored wg4 to pass cleanly, got: %+v", rep2)
	}
}

func TestAuditor_SkipsTunnelsWithoutSNAT(t *testing.T) {
	// wg0 usa SNAT (todas as LANs cobertas);
	// wg1 tem apenas regra automática de loopback (127.0.0.0/8) gerada pelo OPNsense, sem SNAT de LAN.
	col := stubCollector{
		cfgXML: baseConfigXML,
		nat: `
nat on wg0 inet from <SNAT_LANS> to any -> (wg0:0) port 1024:65535
nat on wg1 inet from 127.0.0.0/8 to any -> (wg1:0) port 1024:65535
`,
		rules:  healthyRules,
		tables: map[string][]string{"SNAT_LANS": {"192.168.10.0/24", "192.168.20.0/24"}},
		wgShow: baseWGShow,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}
	if rep.OverallStatus != SeverityOK || rep.Checks[0].Status != SeverityOK {
		t.Fatalf("expected tunnel with only loopback auto-NAT (wg1) not to produce false-positive error, got: %+v", rep.Checks[0])
	}
}

func TestAuditor_IgnoresExcludedSNATSubnets(t *testing.T) {
	cfgWithGuest := strings.Replace(baseConfigXML,
		"</interfaces>",
		`  <opt5><enable>1</enable><descr>VLAN_GUEST</descr><if>vlan50</if><ipaddr>192.168.50.1</ipaddr><subnet>24</subnet></opt5>
  </interfaces>`,
		1,
	)
	col := stubCollector{
		cfgXML: cfgWithGuest,
		nat:    healthyNAT,
		rules:  healthyRules,
		tables: map[string][]string{"SNAT_LANS": {"192.168.10.0/24", "192.168.20.0/24"}},
		wgShow: baseWGShow,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))

	for _, filter := range []string{"192.168.50.0/24", "vlan50", "VLAN_GUEST"} {
		aud.Options = Options{IgnoredSNATSubnets: []string{filter}}
		rep, err := aud.AuditOnce(context.Background())
		if err != nil {
			t.Fatalf("AuditOnce error for filter %q: %v", filter, err)
		}
		if rep.OverallStatus != SeverityOK || rep.Checks[0].Status != SeverityOK {
			t.Fatalf("expected filter %q to ignore VLAN_GUEST in SNAT check, got: %+v", filter, rep.Checks[0])
		}
	}
}

func TestAuditor_SkipsResponderCGNATTunnelsInPinningCheck(t *testing.T) {
	// wg0 tem endpoint fixo (precisa de Pinning/Anti-Leak);
	// wg11 é responder (peer atrás de Starlink CGNAT, <serveraddress> vazio no config.xml, porta efêmera 27452).
	cfg := `<?xml version="1.0"?>
<opnsense>
  <interfaces>
    <wan><enable>1</enable><if>igb0</if><ipaddr>203.0.113.2</ipaddr><subnet>24</subnet><gateway>WAN_FIBRA_GW</gateway></wan>
    <lan><enable>1</enable><descr>LAN</descr><if>igb2</if><ipaddr>192.168.20.1</ipaddr><subnet>24</subnet></lan>
    <opt3><enable>1</enable><descr>WG_FIBRA</descr><if>wg0</if><ipaddr>10.250.0.2</ipaddr><subnet>30</subnet></opt3>
    <opt4><enable>1</enable><descr>WG_CGNAT</descr><if>wg11</if><ipaddr>10.250.11.2</ipaddr><subnet>30</subnet></opt4>
  </interfaces>
  <gateways>
    <gateway_item><interface>opt3</interface><name>WG_FIBRA_GW</name></gateway_item>
    <gateway_item><interface>opt4</interface><name>WG_CGNAT_GW</name></gateway_item>
  </gateways>
  <OPNsense>
    <wireguard>
      <client><clients>
        <client uuid="peer-static"><serveraddress>198.51.100.10</serveraddress></client>
        <client uuid="peer-cgnat"><serveraddress></serveraddress></client>
      </clients></client>
      <server><servers>
        <server uuid="srv-0"><instance>0</instance><peers>peer-static</peers></server>
        <server uuid="srv-11"><instance>11</instance><peers>peer-cgnat</peers></server>
      </servers></server>
    </wireguard>
  </OPNsense>
</opnsense>`

	wgShow := `interface: wg0
  listening port: 51820
peer: AAA=
  endpoint: 198.51.100.10:51820

interface: wg11
  listening port: 51831
peer: BBB=
  endpoint: 148.227.91.63:27452
`
	col := stubCollector{
		cfgXML: cfg,
		nat: `
nat on wg0 inet from <SNAT_LANS> to any -> (wg0:0) port 1024:65535
nat on wg11 inet from <SNAT_LANS> to any -> (wg11:0) port 1024:65535
`,
		rules: `
pass in quick on wg0 reply-to (wg0 10.250.0.1) inet all flags S/SA keep state
pass in quick on wg11 reply-to (wg11 10.250.11.1) inet all flags S/SA keep state
pass out quick route-to (igb0 203.0.113.1) inet proto udp from any to 198.51.100.10 port = 51820 keep state
block drop out quick on igb1 inet proto udp from any to 198.51.100.10 port = 51820
`,
		tables: map[string][]string{"SNAT_LANS": {"192.168.20.0/24"}},
		wgShow: wgShow,
		states: pfstate.Parse(healthyStates),
	}

	var buf bytes.Buffer
	aud := NewAuditor(col, nil, 5*time.Minute, log.New(&buf, "", 0))
	aud.Options = Options{OnlyGatewayTunnels: true}
	rep, err := aud.AuditOnce(context.Background())
	if err != nil {
		t.Fatalf("AuditOnce error: %v", err)
	}
	if rep.OverallStatus != SeverityOK || rep.WarnCount != 0 || rep.Checks[2].Status != SeverityOK {
		t.Fatalf("expected CGNAT responder wg11 to be dispensed from outbound pinning check, got: %+v", rep.Checks[2])
	}
}

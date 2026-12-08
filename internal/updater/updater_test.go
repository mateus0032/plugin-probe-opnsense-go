package updater

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/logic"
)

const sampleOPNXML = `<?xml version="1.0" encoding="utf-8"?>
<opnsense>
  <system><hostname>opn-lab</hostname></system>
  <gateways>
    <gateway_item>
      <name>WAN_FIBRA</name>
      <priority>1</priority>
    </gateway_item>
    <gateway_item>
      <name>STARLINK</name>
      <priority>2</priority>
    </gateway_item>
    <gateway_item>
      <name>OLD_GW</name>
      <priority>3</priority>
    </gateway_item>
    <gateway_group>
      <name>WAN_GRP</name>
      <item>WAN_FIBRA|1</item>
      <item>STARLINK|2</item>
    </gateway_group>
  </gateways>
</opnsense>
`

func TestUpdaterDefaultAndGroups(t *testing.T) {
	dir := t.TempDir()
	xmlPath := filepath.Join(dir, "config.xml")
	if err := os.WriteFile(xmlPath, []byte(sampleOPNXML), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.ConfigXML = xmlPath
	u := NewXMLUpdater(cfg, nil)

	var cmds [][]string
	u.RunConfigctl = func(args ...string) bool {
		cmds = append(cmds, args)
		return true
	}

	if cur := u.GetCurrentGatewayFromXML(); cur != "WAN_FIBRA" {
		t.Fatalf("expected WAN_FIBRA, got %q", cur)
	}

	// Switch Default Link to STARLINK
	ok := u.UpdateDefaultGatewayPriorities("STARLINK", []logic.GatewayResult{
		{Probe: config.GatewayProbe{GatewayName: "STARLINK"}},
		{Probe: config.GatewayProbe{GatewayName: "WAN_FIBRA"}},
	})
	if !ok {
		t.Fatal("UpdateDefaultGatewayPriorities failed")
	}
	if u.GetCurrentGatewayFromXML() != "STARLINK" {
		t.Fatalf("expected active STARLINK after update, got %q", u.GetCurrentGatewayFromXML())
	}

	// Switch Group WAN_GRP to STARLINK
	ok = u.UpdateGatewayGroupTiers("STARLINK", "WAN_GRP", []logic.GatewayResult{
		{Probe: config.GatewayProbe{GatewayName: "STARLINK"}},
		{Probe: config.GatewayProbe{GatewayName: "WAN_FIBRA"}},
	})
	if !ok {
		t.Fatal("UpdateGatewayGroupTiers failed")
	}

	raw, _ := os.ReadFile(xmlPath)
	s := string(raw)
	for _, want := range []string{
		"<hostname>opn-lab</hostname>",
		"<item>WAN_FIBRA|2</item>",
		"<item>STARLINK|1</item>",
		"<priority>255</priority>",
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected XML to contain %q, got:\n%s", want, s)
		}
	}

	wantCmds := [][]string{
		{"interface", "routes", "configure"},
		{"filter", "reload"},
	}
	if !reflect.DeepEqual(cmds, wantCmds) {
		t.Fatalf("unexpected configctl calls: %v", cmds)
	}
}

const sampleOPN267XML = `<?xml version="1.0" encoding="utf-8"?>
<opnsense>
  <system><hostname>opn-267</hostname></system>
  <gateways>
    <gateway_group uuid="7c1c0999-bfb8-4abb-97ac-9ac1ac1adea7">
      <name>FO_ALLREDE</name>
      <item2>STARLINK_DHCP,TOPFIBRA_PPPOE</item2>
      <item3/>
      <item4/>
      <item5/>
      <item>ALLREDE_PPPOE|1</item>
      <trigger>downlosslatency</trigger>
      <poolopts>round-robin sticky-address</poolopts>
      <descr>FAIL OVER ALLREDE</descr>
    </gateway_group>
    <gateway_group uuid="0f71caa9-73d5-4676-b8f8-f4ce3f3b27c8">
      <name>ROTA_WG_FILIAL</name>
      <item2/>
      <item3/>
      <item4/>
      <item5/>
      <item>GW_MTZ_TOP_JRA_TOP</item>
      <trigger>downlosslatency</trigger>
      <poolopts/>
      <descr>WireGuard</descr>
    </gateway_group>
  </gateways>
</opnsense>
`

func TestUpdaterOPNsense267GatewayGroups(t *testing.T) {
	dir := t.TempDir()
	xmlPath := filepath.Join(dir, "config.xml")
	if err := os.WriteFile(xmlPath, []byte(sampleOPN267XML), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.DefaultConfig()
	cfg.ConfigXML = xmlPath
	u := NewXMLUpdater(cfg, nil)

	var cmds [][]string
	u.RunConfigctl = func(args ...string) bool {
		cmds = append(cmds, args)
		return true
	}

	if cur := u.GetCurrentGroupGatewayFromXML("FO_ALLREDE"); cur != "ALLREDE_PPPOE" {
		t.Fatalf("expected ALLREDE_PPPOE, got %q", cur)
	}
	if cur := u.GetCurrentGroupGatewayFromXML("ROTA_WG_FILIAL"); cur != "GW_MTZ_TOP_JRA_TOP" {
		t.Fatalf("expected GW_MTZ_TOP_JRA_TOP, got %q", cur)
	}

	// Failover FO_ALLREDE -> TOPFIBRA_PPPOE
	ok := u.UpdateGatewayGroupTiers("TOPFIBRA_PPPOE", "FO_ALLREDE", []logic.GatewayResult{
		{Probe: config.GatewayProbe{GatewayName: "TOPFIBRA_PPPOE"}},
		{Probe: config.GatewayProbe{GatewayName: "ALLREDE_PPPOE"}},
		{Probe: config.GatewayProbe{GatewayName: "STARLINK_DHCP"}},
	})
	if !ok {
		t.Fatal("UpdateGatewayGroupTiers FO_ALLREDE failed")
	}

	// Failover ROTA_WG_FILIAL (tinha <item2/> vazio) -> GW_MTZ_ALL_JRA_SATT
	ok = u.UpdateGatewayGroupTiers("GW_MTZ_ALL_JRA_SATT", "ROTA_WG_FILIAL", []logic.GatewayResult{
		{Probe: config.GatewayProbe{GatewayName: "GW_MTZ_ALL_JRA_SATT"}},
		{Probe: config.GatewayProbe{GatewayName: "GW_MTZ_TOP_JRA_TOP"}},
		{Probe: config.GatewayProbe{GatewayName: "GW_MTZ_TOP_JRA_SATT"}},
	})
	if !ok {
		t.Fatal("UpdateGatewayGroupTiers ROTA_WG_FILIAL failed")
	}

	if cur := u.GetCurrentGroupGatewayFromXML("FO_ALLREDE"); cur != "TOPFIBRA_PPPOE" {
		t.Fatalf("expected TOPFIBRA_PPPOE after switch, got %q", cur)
	}
	if cur := u.GetCurrentGroupGatewayFromXML("ROTA_WG_FILIAL"); cur != "GW_MTZ_ALL_JRA_SATT" {
		t.Fatalf("expected GW_MTZ_ALL_JRA_SATT after switch, got %q", cur)
	}

	raw, _ := os.ReadFile(xmlPath)
	s := string(raw)
	for _, want := range []string{
		`<gateway_group uuid="7c1c0999-bfb8-4abb-97ac-9ac1ac1adea7">`,
		`<item>TOPFIBRA_PPPOE</item>`,
		`<item2>ALLREDE_PPPOE,STARLINK_DHCP</item2>`,
		`<item>GW_MTZ_ALL_JRA_SATT</item>`,
		`<item2>GW_MTZ_TOP_JRA_TOP,GW_MTZ_TOP_JRA_SATT</item2>`,
	} {
		if !strings.Contains(s, want) {
			t.Fatalf("expected XML to contain %q, got:\n%s", want, s)
		}
	}
	if strings.Contains(s, "|1") || strings.Contains(s, "|2") {
		t.Fatalf("26.7+ schema should not contain legacy '|tier' markers, got:\n%s", s)
	}

	// Chamada repetida com mesmo estado deve ser idempotente (sem novo filter reload)
	beforeCmds := len(cmds)
	ok = u.UpdateGatewayGroupTiers("TOPFIBRA_PPPOE", "FO_ALLREDE", []logic.GatewayResult{
		{Probe: config.GatewayProbe{GatewayName: "TOPFIBRA_PPPOE"}},
		{Probe: config.GatewayProbe{GatewayName: "ALLREDE_PPPOE"}},
		{Probe: config.GatewayProbe{GatewayName: "STARLINK_DHCP"}},
	})
	if !ok || len(cmds) != beforeCmds {
		t.Fatalf("expected idempotent update with no extra reload, cmds=%v", cmds)
	}
}

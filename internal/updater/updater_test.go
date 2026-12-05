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

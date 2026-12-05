package xmlconfig

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadSnapshotDefaultAndGroups(t *testing.T) {
	dir := t.TempDir()
	xmlPath := filepath.Join(dir, "config.xml")
	content := `<?xml version="1.0"?>
<opnsense>
  <OPNsense>
    <ProbeLink>
      <general>
        <enabled>1</enabled>
        <monitor_name>MainWAN</monitor_name>
        <targets>[{"host":"1.1.1.1","method":"icmp"},{"host":"web.whatsapp.com","method":"tcp","port":443}]</targets>
        <gateways>[{"interface":"WAN_DHCP","monitor_ip":""},{"gateway_name":"STARLINK","monitor_ip":"9.9.9.9","monitor_method":"dns","monitor_port":53}]</gateways>
        <strategy>loss_then_latency</strategy>
        <loss_threshold>4.5</loss_threshold>
        <lat_threshold>60</lat_threshold>
        <check_interval>5</check_interval>
        <fail_count>3</fail_count>
        <recover_count>6</recover_count>
      </general>
      <groups_json>[{"enabled":true,"gateway_group":"LINK_GRP","targets":[{"host":"8.8.8.8","method":"icmp"}],"gateways":[{"interface":"WAN1"},{"interface":"WAN2"}],"check_interval":3,"fail_count":2,"recover_count":4},{"enabled":false,"gateway_group":"DISABLED_GRP"}]</groups_json>
    </ProbeLink>
  </OPNsense>
</opnsense>`
	if err := os.WriteFile(xmlPath, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	loader := NewCachedLoader(xmlPath)
	snap := loader.Load()

	if snap.Default.Config == nil || !snap.Default.Config.Enabled {
		t.Fatalf("expected enabled default config")
	}
	if len(snap.Default.Config.Targets) != 2 || snap.Default.Config.Targets[1].Port != 443 {
		t.Fatalf("unexpected default targets: %+v", snap.Default.Config.Targets)
	}
	if len(snap.Default.Gateways) != 2 || snap.Default.Gateways[1].MonitorMethod != "dns" {
		t.Fatalf("unexpected default gateways: %+v", snap.Default.Gateways)
	}
	if len(snap.Groups) != 1 || snap.Groups[0].Config.GatewayGroup != "LINK_GRP" {
		t.Fatalf("unexpected groups: %+v", snap.Groups)
	}

	// Second call hits cache
	snap2 := loader.Load()
	if len(snap2.Groups) != 1 {
		t.Fatalf("cache hit failed")
	}
}

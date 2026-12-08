package workers

import (
	"context"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/logic"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
)

type fakePing struct {
	res map[string]ping.CheckResult
}

func (f *fakePing) CheckGateway(_ context.Context, p config.GatewayProbe, _ []config.TargetConfig, _ int) ping.CheckResult {
	return f.res[p.GatewayName]
}

type fakeUpd struct {
	xmlActive string
	defCalls  []string
	grpCalls  []string
}

func (f *fakeUpd) GetCurrentGatewayFromXML() string { return f.xmlActive }
func (f *fakeUpd) GetCurrentGroupGatewayFromXML(_ string) string {
	return f.xmlActive
}
func (f *fakeUpd) UpdateDefaultGatewayPriorities(best string, _ []logic.GatewayResult) bool {
	f.defCalls = append(f.defCalls, best)
	f.xmlActive = best
	return true
}
func (f *fakeUpd) UpdateGatewayGroupTiers(best, _ string, _ []logic.GatewayResult) bool {
	f.grpCalls = append(f.grpCalls, best)
	return true
}

func TestProcessDefaultAndGroupHysteresis(t *testing.T) {
	dir := t.TempDir()
	db, err := database.NewManager(filepath.Join(dir, "probelink.sqlite"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()

	upd := &fakeUpd{xmlActive: "WAN1"}
	fp := &fakePing{res: map[string]ping.CheckResult{
		"WAN1":     {Loss: 100.0, Latency: 0},
		"STARLINK": {Loss: 0.0, Latency: 20},
	}}
	hist := NewHistoryStore()

	defEntry := config.DefaultEntry{
		Config: &config.DefaultConfigData{
			Enabled: true, Strategy: "loss_then_latency", LossThreshold: 3, LatThreshold: 50,
			CheckInterval: 1, FailCount: 2, RecoverCount: 3,
			Targets: []config.TargetConfig{{Host: "1.1.1.1", Method: "icmp"}},
		},
		Gateways: []config.GatewayProbe{{GatewayName: "WAN1"}, {GatewayName: "STARLINK"}},
	}

	// 2 cycles bad -> failover to STARLINK
	ProcessDefault(context.Background(), defEntry, db, fp, upd, hist, 0.4, 5, true, nil)
	if len(upd.defCalls) != 0 {
		t.Fatalf("unexpected early switch: %v", upd.defCalls)
	}
	ProcessDefault(context.Background(), defEntry, db, fp, upd, hist, 0.4, 5, true, nil)
	if !reflect.DeepEqual(upd.defCalls, []string{"STARLINK"}) {
		t.Fatalf("expected failover to STARLINK, got %v", upd.defCalls)
	}

	// WAN1 recovers -> requires recover_count=3 cycles to failback
	fp.res["WAN1"] = ping.CheckResult{Loss: 0.0, Latency: 10}
	hist.EWMA["def_WAN1"] = [2]float64{0, 10}
	ProcessDefault(context.Background(), defEntry, db, fp, upd, hist, 0.4, 5, true, nil)
	ProcessDefault(context.Background(), defEntry, db, fp, upd, hist, 0.4, 5, true, nil)
	if len(upd.defCalls) != 1 {
		t.Fatalf("expected no failback before recover_count=3, got %v", upd.defCalls)
	}
	ProcessDefault(context.Background(), defEntry, db, fp, upd, hist, 0.4, 5, true, nil)
	if !reflect.DeepEqual(upd.defCalls, []string{"STARLINK", "WAN1"}) {
		t.Fatalf("expected failback to WAN1 on cycle 3, got %v", upd.defCalls)
	}
}

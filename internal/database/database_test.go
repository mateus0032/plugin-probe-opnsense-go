package database

import (
	"database/sql"
	"path/filepath"
	"testing"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
)

func TestDatabaseManagerDefaultGroupAndMigration(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "probelink.sqlite")

	// Pre-create legacy grp_state with INTEGER PRIMARY KEY to verify auto-migration
	rawDB, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	_, err = rawDB.Exec(`CREATE TABLE grp_state (group_id INTEGER PRIMARY KEY, current_gateway TEXT, pending_gateway TEXT, pending_count INTEGER DEFAULT 0, last_run REAL DEFAULT 0)`)
	if err != nil {
		t.Fatal(err)
	}
	_ = rawDB.Close()

	m, err := NewManager(dbPath, nil)
	if err != nil {
		t.Fatalf("NewManager failed: %v", err)
	}
	defer m.Close()

	// Text group_id must now succeed after migration
	if err := m.UpdateGrpState(config.StateData{GroupID: "LINK1", CurrentGateway: "WAN1", PendingCount: 1, LastRun: 100}); err != nil {
		t.Fatalf("UpdateGrpState with TEXT group_id failed: %v", err)
	}
	if got := m.GetGroupState("LINK1"); got.CurrentGateway != "WAN1" {
		t.Fatalf("unexpected grp state: %+v", got)
	}

	if err := m.UpdateDefState(config.DefaultStateData{CurrentGateway: "WAN_DHCP", PendingCount: 0, LastRun: 50}); err != nil {
		t.Fatal(err)
	}
	if got := m.GetDefaultState(); got.CurrentGateway != "WAN_DHCP" {
		t.Fatalf("unexpected def state: %+v", got)
	}

	if err := m.UpdateDefStatusBatch([]StatusRecord{
		{GatewayName: "WAN_DHCP", Interface: "wan", Loss: 0, Latency: 12, Status: "online", Details: "[]"},
		{GatewayName: "STARLINK", Interface: "opt1", Loss: 1, Latency: 35, Status: "online", Details: "[]"},
	}); err != nil {
		t.Fatal(err)
	}
	if err := m.UpdateGrpStatusBatch([]StatusRecord{
		{GroupID: "LINK1", GatewayName: "WAN1", Interface: "wan", Loss: 0, Latency: 10, Status: "online", Details: "[]"},
	}); err != nil {
		t.Fatal(err)
	}

	var defCnt, grpCnt int
	_ = m.DB().QueryRow("SELECT COUNT(*) FROM def_status").Scan(&defCnt)
	_ = m.DB().QueryRow("SELECT COUNT(*) FROM grp_status").Scan(&grpCnt)
	if defCnt != 2 || grpCnt != 1 {
		t.Fatalf("expected 2 def & 1 grp rows, got %d & %d", defCnt, grpCnt)
	}

	defMap := m.GetAllDefStatuses()
	if defMap["WAN_DHCP"] != "online" || defMap["STARLINK"] != "online" {
		t.Fatalf("unexpected def statuses map: %+v", defMap)
	}
	grpMap := m.GetAllGrpStatuses("LINK1")
	if grpMap["WAN1"] != "online" {
		t.Fatalf("unexpected grp statuses map: %+v", grpMap)
	}

	if err := m.SaveWatchdogStatus(WatchdogStatusRecord{
		TotalPFStates:  120,
		TotalStale:     3,
		TotalProtected: 2,
		DryRun:         true,
		FindingsJSON:   `[{"gateway_name":"WG_FIBRA_GW","stale_count":3}]`,
		LastScan:       1700000000.5,
	}); err != nil {
		t.Fatalf("SaveWatchdogStatus failed: %v", err)
	}

	ws := m.GetWatchdogStatus()
	if ws.TotalPFStates != 120 || ws.TotalStale != 3 || ws.TotalProtected != 2 || !ws.DryRun || ws.LastScan != 1700000000.5 {
		t.Fatalf("unexpected WatchdogStatusRecord: %+v", ws)
	}
}

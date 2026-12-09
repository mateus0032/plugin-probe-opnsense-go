package watchdog

import (
	"encoding/json"
	"net"
	"strings"

	"github.com/mateus0032/probelink-opnsense-go/internal/config"
	"github.com/mateus0032/probelink-opnsense-go/internal/database"
	"github.com/mateus0032/probelink-opnsense-go/internal/ping"
	"github.com/mateus0032/probelink-opnsense-go/internal/xmlconfig"
)

// SourceResolver abstrai ping.Engine.ResolveSource para desacoplar testes.
type SourceResolver interface {
	ResolveSource(identifiers ...string) ping.SourceInfo
}

// LiveTopologyProvider constrói a lista de túneis monitorados a partir do
// config.xml (CachedLoader), telemetria SQLite (def_status/grp_status) e
// resolução de interfaces/IPs do PingEngine.
type LiveTopologyProvider struct {
	Loader   *xmlconfig.CachedLoader
	DB       *database.Manager
	Resolver SourceResolver
}

// ListMonitoredTunnels retorna o snapshot atual dos gateways/túneis monitorados.
func (p *LiveTopologyProvider) ListMonitoredTunnels() []MonitoredTunnel {
	if p.Loader == nil || p.DB == nil {
		return nil
	}
	snap := p.Loader.Load()
	var out []MonitoredTunnel

	// 1. Default Link
	if snap.Default.Config != nil && snap.Default.Config.Enabled && len(snap.Default.Gateways) > 0 {
		defState := p.DB.GetDefaultState()
		defStatuses := p.DB.GetAllDefStatuses()
		out = append(out, p.buildTunnels("__default__", snap.Default.Gateways, defState.CurrentGateway, defStatuses)...)
	}

	// 2. Gateway Groups
	for _, grp := range snap.Groups {
		if len(grp.Gateways) == 0 {
			continue
		}
		gid := grp.Config.GatewayGroup
		grpState := p.DB.GetGroupState(gid)
		grpStatuses := p.DB.GetAllGrpStatuses(gid)
		out = append(out, p.buildTunnels(gid, grp.Gateways, grpState.CurrentGateway, grpStatuses)...)
	}

	return out
}

func (p *LiveTopologyProvider) buildTunnels(groupID string, probes []config.GatewayProbe, activeGW string, statuses map[string]string) []MonitoredTunnel {
	out := make([]MonitoredTunnel, 0, len(probes))
	for i, probe := range probes {
		var iface string
		var localIP net.IP
		if p.Resolver != nil {
			src := p.Resolver.ResolveSource(probe.GatewayName, probe.Interface)
			if src.Known {
				iface = src.Iface
				localIP = net.ParseIP(strings.TrimSpace(src.IP))
			}
		}
		if localIP == nil && probe.LocalIP != "" {
			localIP = net.ParseIP(strings.TrimSpace(probe.LocalIP))
		}
		remoteIP := net.ParseIP(strings.TrimSpace(probe.MonitorIP))

		st := statuses[probe.GatewayName]
		if st == "" {
			st = "unknown"
		}

		out = append(out, MonitoredTunnel{
			GroupID:     groupID,
			GatewayName: probe.GatewayName,
			Interface:   iface,
			LocalIP:     localIP,
			RemoteIP:    remoteIP,
			Status:      st,
			IsPrimary:   i == 0,
			IsActive:    strings.EqualFold(strings.TrimSpace(activeGW), strings.TrimSpace(probe.GatewayName)),
		})
	}
	return out
}

// DBReportSink persiste o relatório do Watchdog na tabela watchdog_status do SQLite.
type DBReportSink struct {
	DB *database.Manager
}

// SaveWatchdogReport grava o último relatório do Watchdog no SQLite.
func (s *DBReportSink) SaveWatchdogReport(report ScanReport) error {
	if s.DB == nil {
		return nil
	}
	findingsBytes, err := json.Marshal(report.Findings)
	if err != nil {
		findingsBytes = []byte("[]")
	}
	return s.DB.SaveWatchdogStatus(database.WatchdogStatusRecord{
		TotalPFStates:  report.TotalPFStates,
		TotalStale:     report.TotalStale,
		TotalProtected: report.TotalProtected,
		DryRun:         report.DryRun,
		FindingsJSON:   string(findingsBytes),
		LastScan:       float64(report.Timestamp.UnixNano()) / 1e9,
	})
}
